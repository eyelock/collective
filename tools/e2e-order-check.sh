#!/usr/bin/env bash
# 1:1 check between tests/e2e/*.sh chapter scripts and the e2e entries in
# docs/feature-reference/order.yaml (0.6-closeout S5, #432).
#
# Guards three things that have each bitten us before:
#   1. Chapter-number collisions — two scripts claiming the same leading NN
#      (#450: 62-silver-evals.sh vs 62-member-offboarding.sh). `make
#      test-e2e-NN` can only ever run one of them, silently.
#   2. order.yaml drift — an e2e: entry pointing at a script that doesn't
#      exist, or two entries pointing at the same script.
#   3. Orphan scripts — a numbered chapter script with no order.yaml entry
#      and not on the explicit ALLOWLIST below.
#
# The ALLOWLIST covers real chapters that intentionally have no public
# tutorial/feature-reference page (internal RBAC/CLI/eval-harness coverage,
# or the suite's own health precondition) — not a loophole for new chapters
# to skip documentation. Adding to it should be rare and deliberate.
#
# Run via: make e2e-order-check

set -euo pipefail
REPO_ROOT="$(git -C "$(dirname "$0")" rev-parse --show-toplevel)"
E2E_DIR="$REPO_ROOT/tests/e2e"
ORDER_YAML="$REPO_ROOT/docs/feature-reference/order.yaml"

# Chapters that intentionally carry no docs/feature-reference/*.md page.
ALLOWLIST=(
  "00-health.sh"               # suite precondition, not a feature tutorial
  "22-billing-admin-rbac.sh"   # RBAC foundation for ch17; no separate narrative
  "35-billing-cli.sh"          # CLI-parity coverage for ch17/22; no separate narrative
  "54-agent-ownership-transfer.sh"
  "55-partner-invite.sh"
  "56-cost-metering.sh"
  "59-external-identity-resolution.sh"
  "63-trigger-evals.sh"        # internal eval-harness coverage alongside ch62/64
  "71-agent-evals.sh"          # agent evals (ADR-0177); narrative is docs/tutorial/test-your-agent.md
  "72-concierge-journey-evals.sh" # internal eval-harness coverage (issue #507), no separate narrative
  "73-primary-skill-classification.sh"  # internal ADR-0159 R3 coverage; no separate tutorial page yet
  "74-routing-candidates.sh"   # internal ADR-0159 R2 coverage; no separate tutorial page yet
  "75-inbound-webhook-trust.sh"  # ADR-0093 inbound trust rule; no separate tutorial page
  "76-workspace-ownership.sh"    # workspace ownership checks; no separate tutorial page
  "77-proving-handles.sh"        # proving an external handle; no separate tutorial page
  "78-evals-token.sh"          # refusals of the evals:run token (ADR-0198); its narrative is ch79's tutorial
  "79-evals-from-ci-and-agent.sh" # narrative is docs/tutorial/run-evals-from-ci-and-a-coding-agent.md
)

python3 - "$E2E_DIR" "$ORDER_YAML" "${ALLOWLIST[@]}" <<'PYEOF'
import sys, os, re, glob

e2e_dir, order_yaml = sys.argv[1], sys.argv[2]
allowlist = set(sys.argv[3:])

scripts = sorted(
    os.path.basename(f)
    for f in glob.glob(os.path.join(e2e_dir, "[0-9][0-9]-*.sh"))
)

# Parse "e2e:" values from order.yaml (no external deps — just regex the lines).
manifest_entries = []  # list of (slug, e2e_value_or_None)
current_slug = None
with open(order_yaml) as f:
    for line in f:
        m = re.search(r'slug:\s*"?([a-z][a-z0-9-]+)"?', line)
        if m:
            current_slug = m.group(1)
            continue
        m = re.search(r'e2e:\s*(null|"([^"]+)")', line)
        if m:
            manifest_entries.append((current_slug, m.group(2)))

manifest_scripts = [(slug, e2e) for slug, e2e in manifest_entries if e2e]

errors = []

# 1. Chapter-number collisions.
by_number = {}
for s in scripts:
    num = s.split("-", 1)[0]
    by_number.setdefault(num, []).append(s)
for num, names in sorted(by_number.items()):
    if len(names) > 1:
        errors.append(f"  CHAPTER COLLISION  '{num}' claimed by: {', '.join(sorted(names))}")

# 2. order.yaml entries pointing at a script that doesn't exist.
script_set = set(scripts)
for slug, e2e in manifest_scripts:
    if e2e not in script_set:
        errors.append(f"  MISSING SCRIPT  order.yaml slug '{slug}' -> e2e: \"{e2e}\" (no such file under tests/e2e/)")

# 2b. Two order.yaml entries pointing at the same script.
seen = {}
for slug, e2e in manifest_scripts:
    seen.setdefault(e2e, []).append(slug)
for e2e, slugs in seen.items():
    if len(slugs) > 1:
        errors.append(f"  DUPLICATE MAPPING  e2e: \"{e2e}\" claimed by slugs: {', '.join(slugs)}")

# 3. Orphan scripts: no order.yaml entry, not allowlisted.
mapped = {e2e for _, e2e in manifest_scripts}
for s in scripts:
    if s not in mapped and s not in allowlist:
        errors.append(f"  MISSING ENTRY  {s}  (no order.yaml e2e: entry and not on the ALLOWLIST in tools/e2e-order-check.sh)")

# 4. Allowlist entries that no longer correspond to a real script (keep the list honest).
for a in sorted(allowlist):
    if a not in script_set:
        errors.append(f"  STALE ALLOWLIST ENTRY  {a}  (listed in tools/e2e-order-check.sh ALLOWLIST but no such script exists)")

if errors:
    print("e2e-order-check FAILED:")
    for e in errors:
        print(e)
    sys.exit(1)

print(f"e2e-order-check OK — {len(scripts)} chapter scripts, {len(manifest_scripts)} order.yaml e2e entries, "
      f"{len(allowlist)} allowlisted non-tutorial chapters, no collisions.")
PYEOF
