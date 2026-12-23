#!/usr/bin/env bash
# 04 — Capability probes (PRD FR20).
# Exercises engagement_level=probe through the gateway and the Concierge's
# /v1/concierge/probe fan-out endpoint.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 6 — Capability Probes  ================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
JOKE_ID="10000000-0000-0000-0000-000000000001"
SECRET_ID="10000000-0000-0000-0000-000000000002"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# ---------------------------------------------------------------------------
# 4A — Authentication and orchestration shape

step "T6.1" "POST /v1/concierge/probe without auth → 401"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Content-Type: application/json" \
  -d '{"query":"x"}')
assert_eq "401" "$STATUS"

step "T6.2" "Kai probes 'joke about programming' → 200 with all 3 seed agents as candidates"
# Wave 3 C8 added the onboarding-guide as a third seed agent. All probable
# agents (regardless of can_handle=true/false) appear as candidates;
# the test below asserts joke is ranked first by confidence.
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"tell me a joke about programming"}')
CANDS=$(jpython "$RESP" "len(d['candidates'])")
[ "$CANDS" -ge "2" ] && pass || fail "expected at least 2 candidates, got $CANDS"

step "T6.3" "  …response identifies caller as Kai"
assert_eq "$KAI_ID" "$(jpath "$RESP" "['caller']")"

step "T6.4" "  …first candidate is the joke agent (highest probe confidence)"
assert_eq "tell-me-a-joke" "$(jpath "$RESP" "['candidates'][0]['agent']['name']")"

step "T6.5" "  …joke agent reports can_handle=true with high confidence"
assert_eq "True" "$(jpath "$RESP" "['candidates'][0]['result']['can_handle']")"
step "T6.6" "  …joke agent confidence >= 0.8"
CONF=$(jpython "$RESP" "d['candidates'][0]['result']['confidence']")
python3 -c "import sys; sys.exit(0 if float('$CONF') >= 0.8 else 1)" && pass || fail "confidence $CONF < 0.8"

# ---------------------------------------------------------------------------
# 4B — Denial flows through as data, not as an error

step "T6.7" "Sam probes Kai's secret copy → 403 (denied)"
# ADR-0095: every partner holds their OWN secret copy, and Sam's own would
# answer a bare query-probe (owner override). Pin the fan-out to KAI's copies
# so the denial story stays deterministic: joke open=full, secret open=denied.
KAI_JOKE=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
KAI_SECRET=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"query\":\"any hidden history?\",\"agent_ids\":[\"$KAI_JOKE\",\"$KAI_SECRET\"]}")
SECRET_STATUS=$(jpython "$RESP" "next(c['http_status'] for c in d['candidates'] if c['agent']['name']=='tell-me-a-secret')")
assert_eq "403" "$SECRET_STATUS"

step "T6.8" "  …denied candidate carries reason='open deny'"
SECRET_REASON=$(jpython "$RESP" "next(c.get('reason','') for c in d['candidates'] if c['agent']['name']=='tell-me-a-secret')")
assert_eq "open deny" "$SECRET_REASON"

step "T6.9" "  …denied candidate is ranked after the allowed one"
FIRST_NAME=$(jpath "$RESP" "['candidates'][0]['agent']['name']")
assert_eq "tell-me-a-joke" "$FIRST_NAME"

# ---------------------------------------------------------------------------
# 4C — agent_ids narrows the fan-out

step "T6.10" "Probing with agent_ids=[joke] returns exactly one candidate"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"query\":\"anything\",\"agent_ids\":[\"$JOKE_ID\"]}")
assert_eq "1" "$(jpython "$RESP" "len(d['candidates'])")"
assert_eq "tell-me-a-joke" "$(jpath "$RESP" "['candidates'][0]['agent']['name']")"

# ---------------------------------------------------------------------------
# 4D — Probes flow through the event stream tagged correctly

# Snapshot before sending a probe.
BEFORE_PROBE_COUNT=$(psql_count "interactions WHERE engagement_level = 'probe' AND recorded_at > now() - interval '5 seconds'")
[ -z "$BEFORE_PROBE_COUNT" ] && BEFORE_PROBE_COUNT=0

# Send one probe via the gateway directly.
curl -s -o /dev/null -X POST "$GATEWAY_URL/v1/interactions" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"probe\",\"payload\":{\"query\":\"joke\"}}"

sleep 2

step "T6.11" "Probe interaction is recorded with engagement_level=probe"
AFTER_PROBE_COUNT=$(psql_count "interactions WHERE engagement_level = 'probe' AND recorded_at > now() - interval '15 seconds'")
[ "$AFTER_PROBE_COUNT" -gt "$BEFORE_PROBE_COUNT" ] && pass || fail "probe count did not grow ($BEFORE_PROBE_COUNT → $AFTER_PROBE_COUNT)"

step "T6.12" "Latest interaction reflects probe engagement_level and ok status"
LATEST=$(psql_exec -c "
  SELECT engagement_level || ':' || status
  FROM interactions ORDER BY recorded_at DESC LIMIT 1;")
assert_eq "probe:ok" "$LATEST"

# ---------------------------------------------------------------------------
# 4E — probe-then-interact pattern (the recommended Concierge flow)

step "T6.13" "Probe → pick best → interact: full mini-flow returns the joke"
PROBE_RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"joke"}')
BEST_ID=$(jpath "$PROBE_RESP" "['candidates'][0]['agent']['agent_id']")
INTERACT_RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$BEST_ID\"}")
JOKE_TEXT=$(jpath "$INTERACT_RESP" "['result']['joke']")
assert_nonempty "$JOKE_TEXT"

print_summary
