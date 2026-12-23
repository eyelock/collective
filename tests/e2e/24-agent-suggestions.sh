#!/usr/bin/env bash
# 24 — Agent suggestions (Phase 3 #7 — FR25).
#
# The per-Partner, opt-in side of gap awareness: prompts derived from the
# CALLER'S OWN recurring unmatched requests. Surfaced only when pulled, scoped
# to one Partner, advisory only ("optional prompts, not automatic actions").
#
# Uses a per-run nonce in the query text so counts are exact regardless of any
# residual demand_signals from earlier runs.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 24 — Agent suggestions  ==============================="

SECRET_ID="10000000-0000-0000-0000-000000000002"   # ACL open=denied for Sam → probe declines
# Letter-only nonce: the gateway redacts long digit runs (ADR-0034), so a
# numeric nonce would be masked and defeat per-run uniqueness.
NONCE=$(LC_ALL=C tr -dc 'a-z' </dev/urandom | head -c 8)
Q="marine survey logistics $NONCE"        # recurring (3 hits) → should be suggested
Q1="one-off plumbing query $NONCE"        # single hit → below the recurrence floor

SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

urlenc() { python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))" "$1"; }

step "T24.0" "Sam acquires a token"
assert_nonempty "$SAM_TOKEN"

# --- Recurring pattern for Sam: 2 discover-empty + 1 probe-all-declined of Q
step "T24.1" "Sam repeatedly hits the same unmet need (2 discover + 1 probe)"
for _ in 1 2; do
  curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=$(urlenc "$Q")" >/dev/null
done
curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"query\":\"$Q\",\"agent_ids\":[\"$SECRET_ID\"]}" >/dev/null
# A one-off, different need — must NOT become a suggestion (not recurring).
curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=$(urlenc "$Q1")" >/dev/null
pass

step "T24.2" "Sam's /v1/suggestions surfaces the recurring pattern"
sleep 2
SUG=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/suggestions")
FOUND=$(jpython "$SUG" "next((x for x in d['suggestions'] if x['pattern']==\"$Q\"), None) is not None")
assert_eq "True" "$FOUND"

step "T24.3" "  …occurrences = 3 (2 discover + 1 probe)"
assert_eq "3" "$(jpython "$SUG" "next(x['occurrences'] for x in d['suggestions'] if x['pattern']==\"$Q\")")"

step "T24.4" "  …it's an advisory prompt with a concrete action hint"
assert_eq "build_or_request" "$(jpython "$SUG" "next(x['action'] for x in d['suggestions'] if x['pattern']==\"$Q\")")"

step "T24.5" "  …the prompt names the strong signal (an agent was asked and couldn't)"
HAS_STRONG=$(jpython "$SUG" "'no agent could handle it' in next(x['prompt'] for x in d['suggestions'] if x['pattern']==\"$Q\")")
assert_eq "True" "$HAS_STRONG"

step "T24.6" "A one-off need is NOT suggested (below the recurrence floor)"
HAS_ONEOFF=$(jpython "$SUG" "any(x['pattern']==\"$Q1\" for x in d['suggestions'])")
assert_eq "False" "$HAS_ONEOFF"

step "T24.7" "Raising the floor (?min=99) drops the pattern"
SUG_HIGH=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/suggestions?min=99")
assert_eq "False" "$(jpython "$SUG_HIGH" "any(x['pattern']==\"$Q\" for x in d['suggestions'])")"

step "T24.8" "Suggestions are per-Partner — Noor does NOT see Sam's pattern"
NOOR_SUG=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$CONCIERGE_URL/v1/suggestions")
assert_eq "False" "$(jpython "$NOOR_SUG" "any(x['pattern']==\"$Q\" for x in d['suggestions'])")"

# Teardown — this run's demand_signals carry a unique per-run NONCE, so deleting
# by it removes exactly the rows this run created and nothing else. Without this
# the dev DB accumulates "marine survey logistics …" / "…plumbing query …" fuzz
# rows across runs (D4).
psql_exec -c "DELETE FROM demand_signals WHERE query_text LIKE '%$NONCE%';" >/dev/null

print_summary
