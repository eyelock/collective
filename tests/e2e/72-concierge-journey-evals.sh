#!/usr/bin/env bash
# 71 — Concierge front-door journey eval harness, keyless smoke (issue #507).
#
# Where 68 keylessly proves the agent-eval engine's plumbing (ADR-0177), this
# chapter proves the FRONT-DOOR journey harness's plumbing
# (tests/evals/concierge/run.sh + fixtures/journey.evals.json + the new
# gateway POST /v1/evals/judge endpoint) without making a single real model
# call — the live suite itself requires an explicit, operator-attended,
# EVALS_ALLOW_LIVE_SPEND=1 run (see tests/evals/concierge/README.md) and must
# NEVER run as part of the normal e2e flow.
#
# This chapter's job is narrower than a full behavioural proof: keep the
# harness from rotting between scheduled live runs. A real /v1/chat tool-use
# turn's structural shape is already covered keylessly by chapter 40 (T40.3);
# this chapter does not repeat that.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)
HARNESS="$ROOT/tests/evals/concierge/run.sh"
FIXTURE="$ROOT/tests/evals/concierge/fixtures/journey.evals.json"

echo "=== Tutorial 72 — Concierge Journey Evals, keyless smoke (#507) ======"

step "T72.0" "Registry + gateway + concierge reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }
[ "$(http_status "$CONCIERGE_URL/health")" = "200" ] && pass || { fail "concierge down"; print_summary; exit 1; }

step "T72.1" "The fixture is valid JSON with all 6 journey cases"
python3 - "$FIXTURE" <<'PY' && pass || fail "fixture invalid or wrong case count"
import json, sys
d = json.load(open(sys.argv[1]))
evals = d.get("evals", [])
assert len(evals) == 6, f"expected 6 cases, got {len(evals)}"
for c in evals:
    assert c.get("id") and c.get("case") and c.get("messages"), f"case missing required fields: {c}"
PY

step "T72.2" "run.sh with no --run is a dry-run: lists all 6 cases, exits 0, makes no HTTP calls"
OUT=$("$HARNESS" 2>&1); STATUS=$?
[ "$STATUS" = "0" ] && echo "$OUT" | grep -q "6 case(s)" && pass || fail "dry-run output/exit unexpected: $OUT"

step "T72.3" "run.sh --run refuses without EVALS_ALLOW_LIVE_SPEND=1 (no HTTP calls made)"
OUT=$(env -u EVALS_ALLOW_LIVE_SPEND "$HARNESS" --run 2>&1); STATUS=$?
[ "$STATUS" != "0" ] && echo "$OUT" | grep -q "EVALS_ALLOW_LIVE_SPEND" && pass || fail "expected a refusal mentioning the gate var: $OUT"

step "T72.4" "run.sh --run refuses non-interactively without --yes, even with the spend gate set"
OUT=$(EVALS_ALLOW_LIVE_SPEND=1 "$HARNESS" --run < /dev/null 2>&1); STATUS=$?
[ "$STATUS" != "0" ] && echo "$OUT" | grep -q -- "--yes" && pass || fail "expected a refusal mentioning --yes: $OUT"

# ---------------------------------------------------------------------------
# The new external judge endpoint (#507) — validation paths only, no LLM call.

SAM_TOKEN=$(acquire_token sam dev)

step "T72.5" "POST /v1/evals/judge without auth returns 401"
STATUS=$(http_status -X POST "$GATEWAY_URL/v1/evals/judge" \
  -H "Content-Type: application/json" -d '{"assertions":["x"],"output":"y"}')
assert_eq "401" "$STATUS"

step "T72.6" "POST /v1/evals/judge with missing assertions returns 400 (no model call made)"
STATUS=$(http_status -X POST "$GATEWAY_URL/v1/evals/judge" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"output":"a reply"}')
assert_eq "400" "$STATUS"

step "T72.7" "POST /v1/evals/judge with missing output returns 400 (no model call made)"
STATUS=$(http_status -X POST "$GATEWAY_URL/v1/evals/judge" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"assertions":["on task"]}')
assert_eq "400" "$STATUS"

print_summary
