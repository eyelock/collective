#!/usr/bin/env bash
# 21 — Demand signals (Phase 3 #7 — Concierge gap awareness, FR24/FR25).
#
# The Concierge recognises *unmatched demand*: a discovery that matches no
# agent, or a probe slate where every candidate declines. It POSTs the signal
# to the gateway, which emits a demand.unmatched outbox event; the logger lands
# it in the demand_signals table (ADR-0034). The Concierge itself never touches
# Postgres. This PR is the prerequisite for the FR24 gap reports + FR25
# suggestions that build on this table.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 21 — Demand signals (gap awareness)  ==================="

SAM_ID="00000000-0000-0000-0000-000000000003"
SECRET_ID="10000000-0000-0000-0000-000000000002"   # ACL open=denied; Sam can't invoke it

SAM_TOKEN=$(acquire_token sam dev)

step "T21.0" "Sam acquires a token"
assert_nonempty "$SAM_TOKEN"

# ---------------------------------------------------------------------------
# 21A — discover-empty: a text discovery that matches no agent

NONSENSE="quantum cryptography tax litigation"
BEFORE_EMPTY=$(psql_count "demand_signals WHERE signal_type = 'discover-empty' AND caller_partner = '$SAM_ID'")

step "T21.1" "Sam discovers an unserved topic → zero results"
DISCO=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$CONCIERGE_URL/v1/concierge/discover?q=$(python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))" "$NONSENSE")")
RESULT_COUNT=$(jpython "$DISCO" "len(d.get('results', []))")
assert_eq "0" "$RESULT_COUNT"

step "T21.2" "  …a discover-empty demand signal lands in demand_signals"
poll_until 15 "$((BEFORE_EMPTY+1))" psql_count "demand_signals WHERE signal_type = 'discover-empty' AND caller_partner = '$SAM_ID'"
AFTER_EMPTY=$(psql_count "demand_signals WHERE signal_type = 'discover-empty' AND caller_partner = '$SAM_ID'")
assert_eq "1" "$((AFTER_EMPTY - BEFORE_EMPTY))"

step "T21.3" "  …the raw query_text is captured for the gap report"
GOT_QUERY=$(psql_exec -c "
  SELECT query_text FROM demand_signals
  WHERE signal_type = 'discover-empty' AND caller_partner = '$SAM_ID'
  ORDER BY occurred_at DESC LIMIT 1;")
assert_eq "$NONSENSE" "$GOT_QUERY"

# ---------------------------------------------------------------------------
# 21B — probe-all-declined: probe an agent that can't handle the request.
# Probing only tell-me-a-secret (ACL-denied for Sam, and it declines non-secret
# topics anyway) guarantees every candidate declines → the strong signal.

PROBE_Q="schedule my dentist appointment"
BEFORE_DECL=$(psql_count "demand_signals WHERE signal_type = 'probe-all-declined' AND caller_partner = '$SAM_ID'")

step "T21.4" "Sam probes a single agent that can't help → all declined"
PROBE=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"query\":\"$PROBE_Q\",\"agent_ids\":[\"$SECRET_ID\"]}")
# No candidate should report can_handle=true.
ANY_MATCH=$(jpython "$PROBE" "any(c.get('http_status')==200 and (c.get('result') or {}).get('can_handle') is True for c in d['candidates'])")
assert_eq "False" "$ANY_MATCH"

step "T21.5" "  …a probe-all-declined demand signal lands"
poll_until 15 "$((BEFORE_DECL+1))" psql_count "demand_signals WHERE signal_type = 'probe-all-declined' AND caller_partner = '$SAM_ID'"
AFTER_DECL=$(psql_count "demand_signals WHERE signal_type = 'probe-all-declined' AND caller_partner = '$SAM_ID'")
assert_eq "1" "$((AFTER_DECL - BEFORE_DECL))"

# ---------------------------------------------------------------------------
# 21C — negative: a discovery that DOES match must NOT emit a signal

BEFORE_NEG=$(psql_count "demand_signals WHERE caller_partner = '$SAM_ID'")

step "T21.6" "Sam discovers 'joke' → matches tell-me-a-joke, no gap signal"
DISCO2=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=joke")
MATCHED=$(jpython "$DISCO2" "len(d.get('results', []))")
[ "$MATCHED" -ge "1" ] && pass || fail "expected ≥1 result for 'joke', got $MATCHED"

step "T21.7" "  …demand_signals did NOT grow"
sleep 1
AFTER_NEG=$(psql_count "demand_signals WHERE caller_partner = '$SAM_ID'")
assert_eq "0" "$((AFTER_NEG - BEFORE_NEG))"

# ---------------------------------------------------------------------------
# 21D — guard: a blank discovery query is not demand

step "T21.8" "An empty discovery query emits no signal"
BEFORE_BLANK=$(psql_count "demand_signals")
curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=" >/dev/null
sleep 1
AFTER_BLANK=$(psql_count "demand_signals")
assert_eq "0" "$((AFTER_BLANK - BEFORE_BLANK))"

# ---------------------------------------------------------------------------
# 21E — PII redaction at the gateway before storage (ADR-0034)

step "T21.9" "A query containing an email is stored REDACTED, not raw"
PII_Q="email me at leak@example.com about deep sea mining"
curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=$(python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))" "$PII_Q")" >/dev/null
poll_until 15 "1" psql_count "demand_signals WHERE caller_partner = '$SAM_ID' AND query_text LIKE '%deep sea mining%'"
STORED=$(psql_exec -c "
  SELECT query_text FROM demand_signals
  WHERE caller_partner = '$SAM_ID' AND query_text LIKE '%deep sea mining%'
  ORDER BY occurred_at DESC LIMIT 1;")
echo "$STORED" | grep -q "redacted-email" && pass || fail "expected redaction placeholder, got '$STORED'"

step "T21.10" "  …the raw email never landed in the table"
echo "$STORED" | grep -q "leak@example.com" && fail "raw email leaked into demand_signals: '$STORED'" || pass

# ---------------------------------------------------------------------------
# 21F — discover quality: tokenised AND-across-tokens multi-word matching
# (#502). A single-ILIKE-on-the-whole-phrase search never matched a plain-
# English multi-word query; the fix requires every token to match name-or-
# description on the SAME agent row (not "any token matches", which is the
# greedy-OR regression c16db79 pulled back out because it flooded results and
# starved 21A/21B's unmet-demand signal). These two positive cases prove real
# multi-word queries now surface the right collective-starter agent; 21A above
# already proves a genuinely unserved multi-word query still returns zero
# (the "quantum cryptography tax litigation" case) — this is deliberately not
# duplicated here.

# The two target agents are collective-starter fixtures (not migration-seeded);
# seed them if this database hasn't got them yet (fresh CI DB). Idempotent.
ensure_starter_fixtures

step "T21.11" "Sam discovers 'uplifting music' → surfaces pick-me-some-music"
DISCO3=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$CONCIERGE_URL/v1/concierge/discover?q=$(python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))" "uplifting music")")
HAS_MUSIC=$(jpython "$DISCO3" "any(r.get('name')=='pick-me-some-music' for r in d.get('results', []))")
assert_eq "True" "$HAS_MUSIC"

step "T21.12" "Sam discovers 'help me write better' → surfaces say-it-better"
DISCO4=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" \
  "$CONCIERGE_URL/v1/concierge/discover?q=$(python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))" "help me write better")")
HAS_WRITER=$(jpython "$DISCO4" "any(r.get('name')=='say-it-better' for r in d.get('results', []))")
assert_eq "True" "$HAS_WRITER"

# Teardown — remove the demand_signals THIS run created (Sam's fuzz queries), so
# the dev DB doesn't accumulate "quantum cryptography…" / "…dentist…" / "…deep
# sea mining" rows across runs (D4). Scoped to Sam + the exact query texts (the
# PII row is stored redacted, matched by its surviving substring). Leaves any
# other caller's signals untouched.
psql_exec -c "
  DELETE FROM demand_signals
  WHERE caller_partner = '$SAM_ID'
    AND (query_text = '$NONSENSE'
      OR query_text = '$PROBE_Q'
      OR query_text LIKE '%deep sea mining%');" >/dev/null

print_summary
