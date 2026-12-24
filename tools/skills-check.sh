#!/usr/bin/env bash
# Validate every Claude harness artifact in this repo — all skill/agent trees —
# against the agentskills.io spec and the repo's reality. One gate, four trees, plus the marketplace indexes:
#
#   • dev harness        : .agents/skills + .agents/agents (developers of the platform)
#   • partner plugin     : .agents/plugins/collective-partner (what end users install)
#   • foundations plugin : .agents/plugins/collective-foundations/skills (the shared collective-concepts model)
#   • starter plugin     : .agents/plugins/collective-starter (collectives's user-facing starter agents + skills;
#                          installable from the marketplace, and the seed for a collective workspace)
#
# Checks (per tree; some are tree-specific — see TREES below):
#   1. Frontmatter — every SKILL.md / agent has a valid `name` + `description`
#      (name lowercase-hyphen, matches its dir/file, <=64 chars; description 1..1024).
#   2. Path references — every repo path mentioned in a skill/agent/reference .md
#      exists (incl. ../-relative links). Catches deleted-file rot (ENH #317).
#   3. Evals — every skill ships a well-formed evals/evals.json, checked against
#      the EXACT schema services/gateway/skill_silver.go::validateEvals enforces
#      (unique non-zero int ids, a prompt, and at least one assertion OR check
#      per case) — not a hand-rolled approximation of agentskills.io's shape.
#      This is the only gate that would ever catch a shipped skill's evals
#      drifting out of sync with the live engine's schema: a git-shipped skill
#      has no DB row and no eval pipeline, so nothing else re-validates it
#      against the schema once it's merged (ADR-0148 §4).
#   4. Manifest (plugin trees only) — every skill/agent in plugin.json + marketplace.json
#      exists, and every present skill/agent is registered (no orphans). (ENH #318)
#   5. CLI drift (partner tree and the collective-guide skill): every `collective …` command written in a
#      skill/agent maps to a live verb in clients/cli + isn't a known-removed pattern.
#      The partner artifacts are CLI-command-heavy; this is their regression guard (#318).
#   6. Agent-eval fixture shape (ADR-0177, #501) — every <name>.evals.json across
#      BOTH agent-eval fixture homes (.agents/plugins/*/agents/ for plugin-seeded
#      agents; tests/evals/agents/ for migration-seeded ones) is checked against
#      the same case shape (unique non-zero int id, a prompt, >=1 assertion/check)
#      the agent-eval engine enforces — not a tree-scoped check, both homes span
#      trees this gate already covers plus in-repo-only fixtures.
#   7. Marketplaces: the four vendor indexes agree on the marketplace name and on
#      plugin names and sources; each source has a manifest with the same plugin
#      name; the Claude and Cursor manifests of a plugin agree.
#
# Legitimately-absent paths (runtime-generated, gitignored, deliberately retired)
# go in IGNORE_PATHS — keep it short and commented so it can't hide real rot.
#
# Run via: make check-skills
set -euo pipefail
REPO_ROOT="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"

if ! command -v python3 &>/dev/null; then
  echo "skills-check: python3 required" >&2
  exit 1
fi

python3 - "$REPO_ROOT" <<'PYEOF'
import sys, os, re, json, glob

repo_root = sys.argv[1]
errors = []
def err(msg): errors.append(msg)

# --- The trees this gate covers ---------------------------------------------
# Each tree names its skills/agents dirs and which tree-specific checks apply.
TREES = [
    {
        "label": "dev harness (.agents)",
        "skills": ".agents/skills",
        "agents": ".agents/agents",
        "manifest": None,         # not a packaged plugin
        "cli_drift": False,       # references build tooling/prose, not the `collective` CLI surface
        "cli_drift_skills": ["collective-guide"],   # the user-facing skill does name CLI verbs
    },
    {
        "label": "partner plugin",
        "skills": ".agents/plugins/collective-partner/skills",
        "agents": ".agents/plugins/collective-partner/agents",
        "manifest": ".agents/plugins/collective-partner/.claude-plugin/plugin.json",
        "marketplace": ".claude-plugin/marketplace.json",
        "cli_drift": True,        # collective-CLI-command-heavy — guard against verb drift
    },
    {
        "label": "foundations plugin",
        "skills": ".agents/plugins/collective-foundations/skills",
        "agents": ".agents/plugins/collective-foundations/agents",
        "manifest": ".agents/plugins/collective-foundations/.claude-plugin/plugin.json",
        "marketplace": ".claude-plugin/marketplace.json",
        "cli_drift": False,       # conceptual knowledge skill, not CLI-command-bearing
    },
    {
        "label": "starter plugin",
        "skills": ".agents/plugins/collective-starter/skills",
        "agents": ".agents/plugins/collective-starter/agents",
        "manifest": ".agents/plugins/collective-starter/.claude-plugin/plugin.json",
        "marketplace": ".claude-plugin/marketplace.json",
        "cli_drift": False,       # collective's user-facing starter agents/skills — not CLI-bearing
    },
]

# --- Paths legitimately absent from a clean checkout (each MUST have a reason) ---
IGNORE_PATHS = {
    "tests/e2e/last-run.json":                            "runtime-generated by tests/e2e/run-all.sh",
    "infra/terraform/providers/aws/secrets.auto.tfvars":  "intentionally absent (gitignored secret file)",
}

REPO_PREFIXES = (
    "services/", "adapters/", "clients/", "domain/", "libs/", "policy/",
    "tools/", "tests/", "infra/", "docs/", "cmd/",
    ".github/", ".agents/", ".claude/", ".claude-plugin/", ".cursor-plugin/",
)
ROOT_FILES = {
    "docker-compose.yml", "Makefile", "go.work", "go.work.sum",
    ".golangci.yml", ".prettierignore", "package.json", "pnpm-lock.yaml",
}
REL_PREFIXES = ("references/", "scripts/", "assets/")  # resolved against the .md's own dir

NAME_RE = re.compile(r"^[a-z0-9]+(-[a-z0-9]+)*$")
BAD_CHARS = set("*<>{}$ \t…")


def parse_frontmatter(path):
    with open(path, encoding="utf-8") as f:
        text = f.read()
    m = re.match(r"^---\s*\n(.*?)\n---\s*\n", text, re.S)
    if not m:
        return None, text
    fm = {}
    for line in m.group(1).splitlines():
        if line[:1] in (" ", "\t"):           # skip nested keys (metadata: block, etc.)
            continue
        mm = re.match(r"^([A-Za-z0-9_-]+):\s*(.*)$", line)
        if mm:
            fm[mm.group(1)] = mm.group(2).strip().strip('"').strip("'")
    return fm, text


def check_frontmatter(path, expected_name, kind):
    fm, _ = parse_frontmatter(path)
    rel = os.path.relpath(path, repo_root)
    if fm is None:
        err(f"{rel}: missing or malformed YAML frontmatter"); return
    name, desc = fm.get("name", ""), fm.get("description", "")
    if not name:
        err(f"{rel}: frontmatter missing `name`")
    else:
        if len(name) > 64:
            err(f"{rel}: name `{name}` exceeds 64 chars")
        if not NAME_RE.match(name):
            err(f"{rel}: name `{name}` must be lowercase alphanumeric + single hyphens")
        if name != expected_name:
            err(f"{rel}: name `{name}` must match {kind} `{expected_name}`")
    if not desc:
        err(f"{rel}: frontmatter missing `description`")
    elif len(desc) > 1024:
        err(f"{rel}: description is {len(desc)} chars (max 1024)")


def candidate_tokens(text):
    """Backtick spans + markdown link targets, per-line, skipping fenced code."""
    toks, in_fence = [], False
    for line in text.splitlines():
        if line.lstrip().startswith("```"):
            in_fence = not in_fence
            continue
        if in_fence:
            continue
        toks += re.findall(r"`([^`]+)`", line)
        toks += re.findall(r"\]\(([^)]+)\)", line)
    return toks


def check_paths(path):
    rel = os.path.relpath(path, repo_root)
    with open(path, encoding="utf-8") as f:
        text = f.read()
    file_dir = os.path.dirname(path)
    seen = set()
    for raw in candidate_tokens(text):
        tok = raw.strip().rstrip(".,;:)")
        if not tok or tok in seen:
            continue
        seen.add(tok)
        if tok.startswith(("http", "/", "#", "mailto:")):
            continue
        if any(c in BAD_CHARS for c in tok):
            continue
        if tok in ROOT_FILES or tok.startswith(REPO_PREFIXES):
            target, report = os.path.join(repo_root, tok), tok
        elif tok.startswith(REL_PREFIXES):
            target = os.path.join(file_dir, tok)
            report = os.path.relpath(target, repo_root)
        elif tok.startswith(("../", "./")) and tok.endswith(".md"):
            target = os.path.normpath(os.path.join(file_dir, tok))
            report = os.path.relpath(target, repo_root)
        else:
            continue  # prose, command, or bare filename — not a path we resolve
        if report in IGNORE_PATHS:
            continue
        if not os.path.exists(target):
            err(f"{rel}: referenced path does not exist: `{tok}`")


def check_evals(skill_dir, name):
    # Mirrors services/gateway/skill_silver.go::validateEvals exactly (ADR-0148
    # §4) — the live eval engine's schema is the source of truth; this check
    # exists so a git-shipped skill's evals.json can't drift out of sync with
    # it undetected. A shipped skill has no live grade to catch that drift
    # itself (no DB row, no eval pipeline — ADR-0148 §Context), so this is the
    # only gate that would ever notice.
    rel = os.path.relpath(skill_dir, repo_root)
    ej = os.path.join(skill_dir, "evals", "evals.json")
    if not os.path.isfile(ej):
        err(f"{rel}: no evals/evals.json (every skill must ship one)"); return
    try:
        spec = json.load(open(ej, encoding="utf-8"))
    except Exception as e:
        err(f"{rel}/evals/evals.json: invalid JSON ({e})"); return
    if spec.get("skill_name") != name:
        err(f"{rel}/evals/evals.json: skill_name `{spec.get('skill_name')}` != `{name}`")
    cases = spec.get("evals", [])
    if not isinstance(cases, list) or not cases:
        err(f"{rel}/evals/evals.json: no eval cases"); return
    seen_ids = set()
    for c in cases:
        cid = c.get("id")
        label = cid if cid is not None else "?"
        # id: non-zero int (validateEvals: `c.ID == 0` is the only "missing id" check —
        # a float or string id silently zero-values in Go's json.Unmarshal into `int`
        # only if it's a valid int-shaped number; anything else is a decode error there,
        # so it's caught here too by requiring a strict int).
        if not isinstance(cid, int) or isinstance(cid, bool) or cid == 0:
            err(f"{rel}/evals/evals.json: case {label} needs a unique non-zero integer id"); continue
        if cid in seen_ids:
            err(f"{rel}/evals/evals.json: duplicate case id {cid}")
        seen_ids.add(cid)
        if not isinstance(c.get("prompt"), str) or not c.get("prompt", "").strip():
            err(f"{rel}/evals/evals.json: case {cid} needs a prompt")
        # A case is valid with EITHER assertions (LLM-judged) OR checks
        # (deterministic) — not assertions-only. Rejecting a checks-only case
        # here would fail a shipped skill the live engine accepts.
        assertions = c.get("assertions") or []
        checks = c.get("checks") or []
        if not assertions and not checks:
            err(f"{rel}/evals/evals.json: case {cid} needs at least one assertion or check")


def check_manifest(tree, present_skills, present_agents):
    man = os.path.join(repo_root, tree["manifest"])
    if not os.path.isfile(man):
        err(f"{tree['manifest']}: missing"); return
    data = json.load(open(man, encoding="utf-8"))
    # plugin.json skill/agent paths are relative to the plugin SOURCE ROOT — the dir
    # holding .claude-plugin/. That's the repo root for a root-sourced plugin, or
    # plugins/<name>/ for a subdirectory-sourced one. Compare on absolute paths so
    # both layouts validate.
    src_root = os.path.dirname(os.path.dirname(man))
    # A skill may be registered as its directory (idiomatic Claude Code: "./skills/foo/")
    # or as its SKILL.md; an agent is registered as its .md file. Reduce both registered
    # and present paths to a canonical key (the skill dir / agent file) so either form matches.
    def art_key(path):
        n = os.path.normpath(path)
        return n[:-len(os.sep + "SKILL.md")] if n.endswith(os.sep + "SKILL.md") else n
    registered = set(data.get("skills", [])) | set(data.get("agents", []))
    reg_abs = {art_key(os.path.join(src_root, p)) for p in registered}
    for p in registered:
        if not os.path.exists(os.path.join(src_root, p)):
            err(f"{tree['manifest']}: references missing path `{p}`")
    # marketplace paths (if any) — repo-root-relative literal skill/agent .md paths
    mk = tree.get("marketplace")
    if mk and os.path.isfile(os.path.join(repo_root, mk)):
        blob = open(os.path.join(repo_root, mk), encoding="utf-8").read()
        for p in re.findall(r'"((?:skills|agents)/[^"]+\.md)"', blob):
            if not os.path.exists(os.path.join(repo_root, p)):
                err(f"{mk}: references missing path `{p}`")
    # orphan scan — every present skill/agent must be registered (compare canonical keys)
    for p in present_skills + present_agents:
        if art_key(os.path.join(repo_root, p)) not in reg_abs:
            err(f"{p}: present but not registered in {tree['manifest']} (won't load)")


def fenced_and_inline(text):
    """(lineno, text) for fenced-code lines AND inline-backtick spans — for CLI drift."""
    out, in_fence = [], False
    for i, line in enumerate(text.splitlines(), 1):
        if line.lstrip().startswith("```"):
            in_fence = not in_fence
            continue
        if in_fence:
            out.append((i, line))
        else:
            for span in re.findall(r"`([^`]+)`", line):
                out.append((i, span))
    return out


DENY = [
    r" -level ", r"collective agent ", r"collective acl ", r"collective access ",
    r"consultancy submit", r"review open", r"review reply -id", r"review resolve -id",
    r"inbox -filter", r"inbox -status", r"workspace members", r"workspace activity",
    r"notifications -unseen", r"notifications mark-seen", r"-system_prompt",
    r"-response_field", r"classification <open", r"classification <private",
]


def cli_drift(files):
    main_go = os.path.join(repo_root, "clients", "cli", "main.go")
    if not os.path.isfile(main_go):
        err("cli-drift: clients/cli/main.go not found — cannot build verb allowlist"); return
    verbs = set(re.findall(r'case "([a-z0-9][a-z0-9-]*)"', open(main_go, encoding="utf-8").read()))
    for f in files:
        rel = os.path.relpath(f, repo_root)
        for ln, text in fenced_and_inline(open(f, encoding="utf-8").read()):
            if "collective " not in text:
                continue
            for verb in re.findall(r"collective ([a-z][a-z0-9-]*)", text):
                if verb not in verbs:
                    err(f"{rel}:{ln}: unknown verb `collective {verb}` — not in clients/cli")
            for pat in DENY:
                if re.search(pat, text):
                    err(f"{rel}:{ln}: removed CLI pattern `{pat.strip()}` in: {text.strip()}")


def load_json(rel):
    try:
        with open(os.path.join(repo_root, rel), encoding="utf-8") as f:
            return json.load(f)
    except Exception as e:
        err(f"{rel}: missing or invalid JSON ({e})")
        return None


MARKETPLACES = [
    ".claude-plugin/marketplace.json",
    ".cursor-plugin/marketplace.json",
    ".github/plugin/marketplace.json",
    ".agents/plugins/marketplace.json",   # Codex: source is {source, path}
]


def check_marketplaces():
    listed = {}
    for rel in MARKETPLACES:
        data = load_json(rel)
        if data is None:
            continue
        plugins = []
        for p in data.get("plugins", []):
            src = p.get("source")
            if isinstance(src, dict):
                src = src.get("path")
            plugins.append((p.get("name"), src))
        listed[rel] = (data.get("name"), plugins)
    reference = listed.get(MARKETPLACES[0])
    if reference is None:
        return
    for rel, got in listed.items():
        if got != reference:
            err(f"{rel}: marketplace name, plugin names or sources differ from {MARKETPLACES[0]}")
    for name, src in reference[1]:
        if not name or not src:
            err(f"{MARKETPLACES[0]}: a plugin has no name or source"); continue
        rels = [os.path.normpath(os.path.join(src, d, "plugin.json"))
                for d in (".claude-plugin", ".cursor-plugin")]
        claude, cursor = (load_json(r) for r in rels)
        if claude is None or cursor is None:
            continue
        for r, man in zip(rels, (claude, cursor)):
            if man.get("name") != name:
                err(f"{r}: name `{man.get('name')}` != marketplace entry `{name}`")
        # Product plugins list skills and agents for Claude Code only; Cursor
        # finds them in their folders. Everything the two share must match.
        for key in sorted(set(claude) & set(cursor)):
            if claude[key] != cursor[key]:
                err(f"{rels[1]}: `{key}` differs from {rels[0]}")
        for p in claude.get("skills", []) + claude.get("agents", []):
            if not os.path.exists(os.path.join(repo_root, src, p)):
                err(f"{rels[0]}: references missing path `{p}`")


# --- walk every tree ---------------------------------------------------------
for tree in TREES:
    skills_dir = os.path.join(repo_root, tree["skills"])
    agents_dir = os.path.join(repo_root, tree["agents"])
    drift_files, present_skills, present_agents = [], [], []
    user_drift_files = []

    if os.path.isdir(skills_dir):
        for entry in sorted(os.listdir(skills_dir)):
            sdir = os.path.join(skills_dir, entry)
            if not os.path.isdir(sdir):
                continue
            skill_md = os.path.join(sdir, "SKILL.md")
            if not os.path.isfile(skill_md):
                err(f"{tree['skills']}/{entry}: no SKILL.md"); continue
            present_skills.append(f"{tree['skills']}/{entry}/SKILL.md")
            check_frontmatter(skill_md, entry, "directory")
            check_evals(sdir, entry)
            for root, _d, files in os.walk(sdir):
                for fn in files:
                    if fn.endswith(".md"):
                        fp = os.path.join(root, fn)
                        check_paths(fp)
                        drift_files.append(fp)
                        if entry in tree.get("cli_drift_skills", []):
                            user_drift_files.append(fp)

    if os.path.isdir(agents_dir):
        for fn in sorted(os.listdir(agents_dir)):
            if not fn.endswith(".md"):
                continue
            apath = os.path.join(agents_dir, fn)
            present_agents.append(f"{tree['agents']}/{fn}")
            check_frontmatter(apath, os.path.splitext(fn)[0], "filename")
            check_paths(apath)
            drift_files.append(apath)

    if tree.get("manifest"):
        check_manifest(tree, present_skills, present_agents)
    if tree.get("cli_drift"):
        cli_drift(drift_files)
    elif user_drift_files:
        cli_drift(user_drift_files)

check_marketplaces()


# --- Agent behavioural eval fixtures (ADR-0177, #501) ------------------------
# Both fixture homes (plugin-seeded agents' sibling <name>.evals.json, and
# migration-seeded agents' tests/evals/agents/<name>.evals.json) get the same
# case-shape check evals/evals.json already gets above — services/gateway/
# skill_silver.go::validateEvals (reused verbatim by the agent-eval engine,
# ADR-0177 §2) is still the one schema both paths mirror.
def check_case_list(path_label, cases):
    if not isinstance(cases, list) or not cases:
        err(f"{path_label}: no eval cases"); return
    seen_ids = set()
    for c in cases:
        cid = c.get("id")
        label = cid if cid is not None else "?"
        if not isinstance(cid, int) or isinstance(cid, bool) or cid == 0:
            err(f"{path_label}: case {label} needs a unique non-zero integer id"); continue
        if cid in seen_ids:
            err(f"{path_label}: duplicate case id {cid}")
        seen_ids.add(cid)
        if not isinstance(c.get("prompt"), str) or not c.get("prompt", "").strip():
            err(f"{path_label}: case {cid} needs a prompt")
        assertions = c.get("assertions") or []
        checks = c.get("checks") or []
        if not assertions and not checks:
            err(f"{path_label}: case {cid} needs at least one assertion or check")


def check_agent_evals_file(path):
    rel = os.path.relpath(path, repo_root)
    try:
        spec = json.load(open(path, encoding="utf-8"))
    except Exception as e:
        err(f"{rel}: invalid JSON ({e})"); return
    check_case_list(rel, spec.get("evals", []))


agent_evals_files = sorted(glob.glob(os.path.join(repo_root, ".agents/plugins/*/agents/*.evals.json")))
in_repo_agent_evals_dir = os.path.join(repo_root, "tests/evals/agents")
if os.path.isdir(in_repo_agent_evals_dir):
    for fn in sorted(os.listdir(in_repo_agent_evals_dir)):
        if fn.endswith(".evals.json"):
            agent_evals_files.append(os.path.join(in_repo_agent_evals_dir, fn))
for p in agent_evals_files:
    check_agent_evals_file(p)

if errors:
    print("skills-check FAILED:")
    for e in sorted(set(errors)):
        print("  ✗ " + e)
    sys.exit(1)

print("skills-check OK, all trees: frontmatter, paths, evals, manifest, CLI verbs, agent-eval fixtures and marketplaces all valid")
PYEOF
