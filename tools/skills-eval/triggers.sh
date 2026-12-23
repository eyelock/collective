#!/usr/bin/env bash
# Trigger evals — does each skill's DESCRIPTION make it activate on the right prompts
# and stay quiet on near-misses? Implements agentskills.io/skill-creation/optimizing-descriptions.
#
# Distinct from run.sh (which tests OUTPUT quality by force-injecting the SKILL.md body).
# Here the description carries the whole burden: each query runs through `claude -p` with
# ONLY the target skill installed as a project skill (copied into an isolated temp dir, so
# it works for plugin skills too — not just .agents/skills), and we watch the stream-json
# for a Skill tool_use of that skill. A query passes when its observed trigger rate matches
# the should_trigger label (threshold 0.5, per the spec).
#
#   tools/skills-eval/triggers.sh <skill|all>                      # dry-run: show the plan
#   tools/skills-eval/triggers.sh report-a-problem --run           # execute (default 3 runs/query)
#   tools/skills-eval/triggers.sh all --run --runs 3 --model sonnet
#
# BILLING: live runs go through headless `claude -p`. By default they bill your Claude
# SUBSCRIPTION (ANTHROPIC_API_KEY is dropped for the run); pass --use-api-key to bill
# console credit instead. Every live run asks for confirmation first (spend varies
# widely); pass --yes to skip the prompt for non-interactive/background runs.
set -euo pipefail
if ! command -v python3 &>/dev/null; then echo "triggers: python3 required" >&2; exit 1; fi

python3 - "$@" <<'PYEOF'
import sys, os, json, subprocess, argparse, shutil, tempfile

ap = argparse.ArgumentParser(prog="skills-triggers")
ap.add_argument("target", help="skill name, or 'all'")
ap.add_argument("--run", action="store_true", help="execute (default: dry-run plan, no model calls)")
ap.add_argument("--runs", type=int, default=3, help="runs per query (default 3 — model behaviour is nondeterministic)")
ap.add_argument("--model", default="sonnet", help="model alias/id for claude -p (default: sonnet)")
ap.add_argument("--max-turns", type=int, default=4, help="bound agent turns per query (default 4)")
ap.add_argument("--yes", action="store_true", help="skip the spend-confirmation prompt (required for non-interactive/background runs)")
ap.add_argument("--use-api-key", action="store_true", help="bill to ANTHROPIC_API_KEY (console credit) instead of the default Claude subscription")
ns = ap.parse_args()

# Billing: default to the Claude subscription by dropping ANTHROPIC_API_KEY from the
# subprocess env (the `claude` CLI prefers the API key when set, which bills console /
# pay-as-you-go credit). --use-api-key keeps it. A live run is gated behind a
# confirmation (or --yes for non-interactive use) because model spend can vary widely.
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
# Same four trees as run.sh: dev harness, partner plugin, foundations plugin, starter plugin.
SKILL_ROOTS = [os.path.join(repo_root, ".agents", "skills"),
               os.path.join(repo_root, ".agents", "plugins", "collective-partner", "skills"),
               os.path.join(repo_root, ".agents", "plugins", "collective-foundations", "skills"),
               os.path.join(repo_root, ".agents", "plugins", "collective-starter", "skills")]

def discover():
    """{name: (skill_dir, triggers.json)} across all trees; first tree wins on a name clash."""
    found = {}
    for root in SKILL_ROOTS:
        if not os.path.isdir(root):
            continue
        for name in sorted(os.listdir(root)):
            sdir = os.path.join(root, name)
            tj = os.path.join(sdir, "evals", "triggers.json")
            if os.path.isdir(sdir) and os.path.isfile(tj) and name not in found:
                found[name] = (sdir, tj)
    return found

skills = discover()
if ns.target != "all":
    skills = {k: v for k, v in skills.items() if k == ns.target}
    if not skills:
        print(f"no skill '{ns.target}' with evals/triggers.json found across {SKILL_ROOTS}")
        sys.exit(1)
if not skills:
    print("no skills with evals/triggers.json found"); sys.exit(1)

def load_queries(tj):
    data = json.load(open(tj, encoding="utf-8"))
    return data["queries"] if isinstance(data, dict) and "queries" in data else data

def check_triggered(query, name, cwd):
    """Run one query; return True/False if the target skill's Skill tool fired, None on error."""
    cmd = ["claude", "-p", query, "--output-format", "stream-json", "--verbose",
           "--max-turns", str(ns.max_turns), "--model", ns.model]
    try:
        out = subprocess.run(cmd, cwd=cwd, capture_output=True, text=True, timeout=240, env=RUN_ENV).stdout
    except Exception:
        return None
    for line in out.splitlines():
        line = line.strip()
        if not line:
            continue
        try:
            obj = json.loads(line)
        except Exception:
            continue
        if obj.get("type") == "assistant":
            for c in (obj.get("message", {}) or {}).get("content", []) or []:
                if c.get("type") == "tool_use" and c.get("name") == "Skill" \
                        and (c.get("input", {}) or {}).get("skill") == name:
                    return True
    return False

if ns.run:
    total = sum(len(load_queries(tj)) * ns.runs for _, (sdir, tj) in skills.items())
    if not confirm_spend(total):
        sys.exit(1)

overall_fail = 0
for name, (sdir, tj) in skills.items():
    queries = load_queries(tj)
    pos = sum(1 for q in queries if q["should_trigger"])
    print(f"\n=== {name} — {len(queries)} queries ({pos} should-trigger, {len(queries)-pos} should-not) ===")
    if not ns.run:
        for q in queries:
            tag = "TRIGGER" if q["should_trigger"] else "no-trig"
            print(f"  [{tag}] ({q.get('split','-')}) {q['query'][:84]}")
        continue

    tmp = tempfile.mkdtemp(prefix=f"trig-{name}-")
    shutil.copytree(sdir, os.path.join(tmp, ".claude", "skills", name))
    results = []
    for q in queries:
        trig = ran = 0
        for _ in range(ns.runs):
            r = check_triggered(q["query"], name, tmp)
            if r is None:
                continue
            ran += 1
            trig += 1 if r else 0
        rate = (trig / ran) if ran else 0.0
        passed = (rate > 0.5) if q["should_trigger"] else (rate < 0.5)
        results.append({**q, "rate": rate, "trig": trig, "ran": ran, "passed": passed})
        mark = "PASS" if passed else "FAIL"
        want = "T" if q["should_trigger"] else "F"
        print(f"  [{mark}] want={want} fired={trig}/{ran} ({q.get('split','-')}) {q['query'][:64]}")
    shutil.rmtree(tmp, ignore_errors=True)

    def pass_rate(split):
        sub = [r for r in results if split is None or r.get("split") == split]
        return (sum(1 for r in sub if r["passed"]), len(sub)) if sub else None
    p, n = pass_rate(None)
    overall_fail += (n - p)
    print(f"  -- {name}: {p}/{n} passed ({(p/n*100):.0f}%)")
    for sp in ("train", "validation"):
        pr = pass_rate(sp)
        if pr:
            print(f"     {sp}: {pr[0]}/{pr[1]} ({(pr[0]/pr[1]*100):.0f}%)")

if ns.run and overall_fail:
    print(f"\n{overall_fail} query/queries did not pass — revise the description(s); see optimizing-descriptions.")
PYEOF
