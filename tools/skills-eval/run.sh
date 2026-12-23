#!/usr/bin/env bash
# Skill eval runner — eval-driven iteration for BOTH skill trees (the dev harness
# under .agents/skills and the plugins under .agents/plugins/), per
# https://agentskills.io/skill-creation/evaluating-skills
#
# For each case in a skill's evals/evals.json it runs the prompt twice through
# headless `claude -p`: once WITH the skill (its SKILL.md body injected via
# --append-system-prompt, so it works regardless of which tree the skill lives in),
# once with ALL SKILLS DISABLED (--disable-slash-commands) as the baseline.
# Outputs + timing land in a workspace dir; with --grade an LLM-judge pass scores
# each assertion.
#
# SAFE BY DEFAULT: with no --run it only prints the plan — no model calls, no spend.
#
# Usage:
#   tools/skills-eval/run.sh [skill|all]            # dry-run: show the plan
#   tools/skills-eval/run.sh collective-infra --run # execute with vs without
#   tools/skills-eval/run.sh all --run --grade      # + LLM-judge the assertions
#   tools/skills-eval/run.sh collective-user --run --model opus
#
# Live runs use --permission-mode bypassPermissions and disallow mutating tools
# (Write/Edit/MultiEdit/NotebookEdit) so a run can read the repo but not change it.
#
# BILLING: live runs go through headless `claude -p`. By default they bill your Claude
# SUBSCRIPTION (ANTHROPIC_API_KEY is dropped for the run); pass --use-api-key to bill
# console credit instead. Every live run asks for confirmation first (spend varies
# widely); pass --yes to skip the prompt for non-interactive/background runs.

set -uo pipefail

if ! command -v python3 &>/dev/null; then
  echo "skills-eval: python3 required" >&2
  exit 1
fi

python3 - "$@" <<'PYEOF'
import argparse, json, os, shlex, subprocess, sys, time

p = argparse.ArgumentParser(prog="skills-eval")
p.add_argument("skill", nargs="?", default="all", help="skill name or 'all'")
p.add_argument("--run", action="store_true", help="actually invoke claude (default: dry-run)")
p.add_argument("--grade", action="store_true", help="LLM-judge each assertion after running")
p.add_argument("--model", default="sonnet", help="model alias/id for claude -p (default: sonnet)")
p.add_argument("--case", type=int, default=None, help="run only this case id (default: all)")
p.add_argument("--max-turns", type=int, default=12, help="bound agent turns per run (default: 12)")
p.add_argument("--yes", action="store_true", help="skip the spend-confirmation prompt (required for non-interactive/background runs)")
p.add_argument("--use-api-key", action="store_true", help="bill to ANTHROPIC_API_KEY (console credit) instead of the default Claude subscription")
ns = p.parse_args()

# Billing: default to the Claude subscription by dropping ANTHROPIC_API_KEY from the
# subprocess env (the `claude` CLI prefers the API key when set, which bills console /
# pay-as-you-go credit). --use-api-key keeps it. Spend via headless `claude -p` can vary
# widely, so a live run is gated behind a confirmation (or --yes for non-interactive use).
RUN_ENV = dict(os.environ)
if not ns.use_api_key:
    RUN_ENV.pop("ANTHROPIC_API_KEY", None)


def confirm_spend(n_calls):
    billing = ("ANTHROPIC_API_KEY (console / pay-as-you-go credit)" if ns.use_api_key
               else "your Claude subscription (ANTHROPIC_API_KEY dropped for this run)")
    print(f"\nAbout to make ~{n_calls} headless `claude -p` call(s) on model '{ns.model}'.")
    print(f"Billing: {billing}.")
    if ns.yes:
        print("(--yes given — proceeding.)")
        return True
    if not sys.stdin.isatty():
        print("Refusing to spend non-interactively without --yes. Re-run with --yes to confirm.", file=sys.stderr)
        return False
    return input("Proceed? [y/N] ").strip().lower() in ("y", "yes")


repo_root = subprocess.check_output(["git", "rev-parse", "--show-toplevel"]).decode().strip()
# Four skill trees: the dev harness (.agents/skills), the partner plugin (skills/),
# the shared foundations plugin (plugins/collective-foundations/skills), and the
# user-facing starter plugin (plugins/collective-starter/skills).
SKILL_ROOTS = [os.path.join(repo_root, ".agents", "skills"),
               os.path.join(repo_root, ".agents", "plugins", "collective-partner", "skills"),
               os.path.join(repo_root, ".agents", "plugins", "collective-foundations", "skills"),
               os.path.join(repo_root, ".agents", "plugins", "collective-starter", "skills")]
ws_root = os.path.join(repo_root, "tools", "skills-eval", "workspace")
stamp = time.strftime("%Y%m%d-%H%M%S")

DISALLOW = ["Write", "Edit", "MultiEdit", "NotebookEdit"]


def claude_cmd(prompt, with_skill, skill, sdir):
    cmd = ["claude", "-p", prompt, "--model", ns.model,
           "--output-format", "json",
           "--permission-mode", "bypassPermissions",
           "--max-turns", str(ns.max_turns),
           "--disallowedTools", *DISALLOW]
    if with_skill:
        # Inject the SKILL.md body directly so the skill is present regardless of
        # tree (partner skills aren't .claude project skills, so a name-hint alone
        # wouldn't load them).
        body = open(os.path.join(sdir, "SKILL.md"), encoding="utf-8").read()
        cmd += ["--append-system-prompt",
                f"A skill named '{skill}' applies to this task. Follow it:\n\n{body}"]
    else:
        cmd += ["--disable-slash-commands"]  # baseline: no skills at all
    return cmd


def discover():
    """(name, evals.json, skill_dir) across both trees; first tree wins on a name clash."""
    out, seen = [], set()
    for root in SKILL_ROOTS:
        if not os.path.isdir(root):
            continue
        names = sorted(os.listdir(root)) if ns.skill == "all" else [ns.skill]
        for n in names:
            sdir = os.path.join(root, n)
            ej = os.path.join(sdir, "evals", "evals.json")
            if os.path.isfile(ej) and n not in seen:
                out.append((n, ej, sdir)); seen.add(n)
    if ns.skill != "all" and not out:
        print(f"skills-eval: no evals/evals.json for skill '{ns.skill}'", file=sys.stderr)
    return out


def run_one(cmd):
    t0 = time.time()
    proc = subprocess.run(cmd, cwd=repo_root, capture_output=True, text=True, env=RUN_ENV)
    wall_ms = int((time.time() - t0) * 1000)
    text, dur, cost = proc.stdout.strip(), None, None
    try:
        env = json.loads(proc.stdout)
        text = env.get("result", proc.stdout).strip()
        dur = env.get("duration_ms")
        cost = env.get("total_cost_usd")
    except Exception:
        pass
    return text, {"duration_ms": dur or wall_ms, "total_cost_usd": cost}


def grade(prompt, answer, assertions):
    rubric = (
        "You are grading one skill-eval case. Given the TASK, the ANSWER, and a list of "
        "ASSERTIONS, decide PASS/FAIL for each assertion with one line of evidence quoting "
        "the answer. Require concrete evidence for a PASS. Respond with ONLY JSON: "
        '{"results":[{"assertion":"...","passed":true,"evidence":"..."}]}\n\n'
        f"TASK:\n{prompt}\n\nANSWER:\n{answer}\n\nASSERTIONS:\n"
        + "\n".join(f"- {a}" for a in assertions)
    )
    cmd = ["claude", "-p", rubric, "--model", ns.model, "--output-format", "json",
           "--permission-mode", "bypassPermissions", "--max-turns", "3",
           "--disallowedTools", *DISALLOW]
    out, _ = run_one(cmd)
    try:
        return json.loads(out[out.index("{"):out.rindex("}") + 1])["results"]
    except Exception:
        return [{"assertion": a, "passed": None, "evidence": "grader output unparseable"} for a in assertions]


suites = discover()
if not suites:
    print("skills-eval: nothing to run", file=sys.stderr)
    sys.exit(1)

if ns.run:
    total = 0
    for _skill, _ej, _sdir in suites:
        _spec = json.load(open(_ej))
        for _c in _spec.get("evals", []):
            if ns.case is not None and _c["id"] != ns.case:
                continue
            total += 2  # with-skill + baseline
            if ns.grade and _c.get("assertions"):
                total += 2  # one judge call per condition
    if not confirm_spend(total):
        sys.exit(1)

for skill, ej, sdir in suites:
    spec = json.load(open(ej))
    src = os.path.relpath(sdir, repo_root)
    cases = [c for c in spec.get("evals", []) if ns.case is None or c["id"] == ns.case]
    print(f"\n=== {skill} ({src}) — {len(cases)} case(s) ===")
    for c in cases:
        cid, prompt = c["id"], c["prompt"]
        if not ns.run:
            print(f"[case {cid}] {prompt}")
            print(f"  with-skill injects {src}/SKILL.md · baseline --disable-slash-commands · "
                  f"assertions: {len(c.get('assertions', []))}")
            continue

        case_dir = os.path.join(ws_root, skill, stamp, f"eval-{cid}")
        for cond, with_skill in (("with_skill", True), ("without_skill", False)):
            d = os.path.join(case_dir, cond)
            os.makedirs(d, exist_ok=True)
            print(f"[case {cid}/{cond}] running…", flush=True)
            answer, timing = run_one(claude_cmd(prompt, with_skill, skill, sdir))
            open(os.path.join(d, "output.txt"), "w").write(answer)
            json.dump(timing, open(os.path.join(d, "timing.json"), "w"), indent=2)
            if ns.grade and c.get("assertions"):
                results = grade(prompt, answer, c["assertions"])
                passed = sum(1 for r in results if r.get("passed") is True)
                summary = {"results": results,
                           "summary": {"passed": passed, "total": len(results)}}
                json.dump(summary, open(os.path.join(d, "grading.json"), "w"), indent=2)
                print(f"  {cond}: {passed}/{len(results)} assertions passed")
        print(f"  → {case_dir}")

if not ns.run:
    print("\n(dry-run — no model calls made. Add --run to execute, --grade to score.)")
PYEOF
