#!/usr/bin/env bash
# api-lint — enforce the mechanically-decidable HTTP path-convention rules from
# ADR-0157 against every registered /v1 route.
#
# Scope (WAVE 1 of #430): the two rules a script can decide with zero false
# positives, exactly the pair ADR-0157 names as lintable —
#
#   S3  no snake_case in a literal path segment  (`agent_drafts` -> `agent-drafts`)
#   S4  no bare top-level RPC verb at the root    (`/v1/interact` -> `/v1/interactions`)
#
# The richer semantic rules (S1 nesting, S2 hyphen-mashed compounds, S6
# singular/plural) need human judgement — a kebab leaf like `collective-default`
# is legal but `llm-models` is not — so they are NOT auto-linted here; they are
# the reviewer's job via docs/architecture/api-design-checklist.md and the
# wave-2 offender sweep (#430).
#
# The full retroactive rename of today's offenders is deferred (wave-2/wave-3).
# Until then the known offenders are GRANDFATHERED below so this gate is
# non-destructive: it fails only on NEW or CHANGED registrations that break the
# rules. Wave-2 fixes each path and deletes its grandfather entry; when the list
# is empty the sweep is complete.
#
# Source of truth = the route-REGISTRATION sites (not call sites, which carry
# placeholder ids). Go 1.22 `mux.Handle[Func]("METHOD /v1/...")` and the
# concierge Fastify `fastify.<verb>(...)("/v1/...")` are both greppable and
# precise. The Fastify extractor scans whole-file text (not line-by-line)
# because most concierge routes split the generic type param and the path
# string across lines, e.g.:
#
#   fastify.get<{ Params: { id: string } }>(
#     "/v1/forums/:id",
#     ...
#
# Run via: make api-lint
set -euo pipefail
REPO_ROOT="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"

if ! command -v python3 &>/dev/null; then
  echo "api-lint: python3 required" >&2
  exit 1
fi

python3 - "$REPO_ROOT" <<'PYEOF'
import sys, os, re, glob

repo = sys.argv[1]

# --- Grandfathered offenders (wave-2 removes these as it renames each path) ---
# METHOD + space + path. Present on the surface today; the offender sweep (#430
# wave-2/3) fixes them. Each line dies when its path is renamed.
GRANDFATHER = {
}

# --- S4 verb denylist: RPC-style actions that must not sit at the root. ---
# A curated denylist (not a heuristic) keeps false positives at zero — every
# legitimate first segment on the surface is a noun/namespace, none of these.
ROOT_VERBS = {
    "interact", "answer", "chat", "broker", "probe", "discover", "search",
    "login", "logout", "register", "submit", "notify", "execute", "invoke",
    "ask", "send", "nominate", "approve", "decline", "resolve", "create",
    "update", "delete", "list", "get", "run",
}

# --- Extract (METHOD, PATH) registrations from every service. ---
routes = set()  # (method, path, srcfile)

# Go: mux.Handle / mux.HandleFunc("METHOD /v1/...")
GO_RE = re.compile(r'mux\.Handle(?:Func)?\(\s*"(GET|POST|PUT|PATCH|DELETE)\s+(/v1/[^"]*)"')
for f in glob.glob(os.path.join(repo, "services", "**", "*.go"), recursive=True):
    if f.endswith("_test.go"):
        continue
    with open(f, encoding="utf-8", errors="replace") as fh:
        for line in fh:
            for m in GO_RE.finditer(line):
                routes.add((m.group(1), m.group(2), f))

# Concierge (TS): fastify.<verb>(...)("/v1/...") — whole-file scan (DOTALL via
# [^(]* on the optional generic) because the path string routinely sits on its
# own line, after a multi-line `<{ ... }>` generic type parameter.
TS_RE = re.compile(r'fastify\.(get|post|put|patch|delete)\s*(?:<[^(]*>)?\s*\(\s*"(/v1/[^"]*)"')
for f in glob.glob(os.path.join(repo, "services", "concierge", "src", "*.ts")):
    with open(f, encoding="utf-8", errors="replace") as fh:
        content = fh.read()
    for m in TS_RE.finditer(content):
        routes.add((m.group(1).upper(), m.group(2), f))

def literal_segments(path):
    # Drop the /v1 prefix, split, ignore Go {param} and Fastify :param
    # placeholders plus query strings.
    tail = path[len("/v1"):].lstrip("/").split("?", 1)[0]
    segs = [s for s in tail.split("/") if s]
    return [s for s in segs if not (s.startswith("{") and s.endswith("}")) and not s.startswith(":")]

violations = []
for method, path, src in sorted(routes):
    key = f"{method} {path.split('?',1)[0]}"
    if key in GRANDFATHER:
        continue
    segs = literal_segments(path)
    rel = os.path.relpath(src, repo)
    # S3 — snake_case in any literal segment
    for s in segs:
        if "_" in s:
            violations.append((key, "S3", f"snake_case segment '{s}' — use kebab-case", rel))
            break
    # S4 — bare top-level RPC verb (first literal segment after /v1)
    if segs and segs[0] in ROOT_VERBS:
        violations.append((key, "S4", f"bare top-level verb '{segs[0]}' — root the action on a resource", rel))

# Grandfather hygiene: an entry that no longer matches any route is stale.
present = {f"{m} {p.split('?',1)[0]}" for (m, p, _s) in routes}
stale = sorted(g for g in GRANDFATHER if g not in present)

if violations or stale:
    print("api-lint FAILED (ADR-0157 path conventions):")
    for key, rule, why, rel in violations:
        print(f"  {rule}  {key}\n         {why}\n         registered in {rel}")
    for g in stale:
        print(f"  STALE GRANDFATHER  {g}\n         no longer registered — remove it from tools/api-lint.sh")
    sys.exit(1)

n_gf = len(GRANDFATHER)
print(f"api-lint OK — {len(routes)} /v1 registrations checked against ADR-0157 "
      f"(S3 snake_case, S4 root verbs); {n_gf} offenders grandfathered for the wave-2 sweep (#430)")
PYEOF
