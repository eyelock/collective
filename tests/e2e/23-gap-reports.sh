#!/usr/bin/env bash
# 23 — Capability gap reports (Phase 3 #7 — FR24).
#
# Builds on tutorial 21 (demand signals). Generates a known cluster of
# unmatched demand — repeated discover-empty + a probe-all-declined for the
# SAME query — then reads the collective-wide gap report and asserts the
# aggregation: total, the strong/weak split, the weighted score, and that the
# `since` + `limit` filters work. The report is read via the Concierge's
# /v1/gaps proxy (which forwards to the gateway's /v1/demand/report).
#
# Repeat-run safe (mirrors scripts 13/32/43): the demand_signals this script
# emits accumulate in the shared table and the gap report sums them across runs,
# so the count assertions are pinned by a clean-before AND a teardown-after that
# delete exactly this query's signals (surgical by query_text, never the table).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 23 — Capability gap reports  =========================="

SECRET_ID="10000000-0000-0000-0000-000000000002"   # ACL open=denied for Sam → probe declines
# A distinctive query that matches no agent and won't collide with other tutorials.
Q="antique clock repair advice"

SAM_TOKEN=$(acquire_token sam dev)

urlenc() { python3 -c "import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))" "$1"; }

step "T23.0" "Sam acquires a token"
assert_nonempty "$SAM_TOKEN"

# Pre-clean residue from a prior run (the end-of-run cleanup below only fires on
# a completed run): demand_signals for THIS query accumulate across repeat runs,
# and the gap report aggregates them all — so without this the total/split/score
# assertions (T23.5-7) would count two runs' worth. Surgical: only this query's
# rows, keyed on the distinctive query_text marker, never the whole table.
psql_exec -c "DELETE FROM demand_signals WHERE query_text='$Q';" >/dev/null 2>&1

# --- Generate a known demand cluster: 2 discover-empty + 1 probe-all-declined
step "T23.1" "Two discoveries of an unserved topic → two discover-empty signals"
for _ in 1 2; do
  curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/concierge/discover?q=$(urlenc "$Q")" >/dev/null
done
pass

step "T23.2" "One probe where the only candidate declines → one probe-all-declined signal"
curl -s -X POST "$CONCIERGE_URL/v1/concierge/probe" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"query\":\"$Q\",\"agent_ids\":[\"$SECRET_ID\"]}" >/dev/null
pass

# --- Read the report
step "T23.3" "GET /v1/gaps returns a collective-scoped report"
sleep 2  # gateway emit → logger drain (500ms) → demand_signals
REPORT=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/gaps")
assert_eq "True" "$(jpython "$REPORT" "d.get('collective_scope') is True")"

step "T23.4" "  …our query appears as a gap, aggregated across both signal types"
# Find the gap row whose normalized query matches Q (already lowercase/single-spaced).
FOUND=$(jpython "$REPORT" "next((g for g in d['gaps'] if g['query']==\"$Q\"), None) is not None")
assert_eq "True" "$FOUND"

step "T23.5" "  …total = 3 (2 discover-empty + 1 probe-all-declined)"
assert_eq "3" "$(jpython "$REPORT" "next(g['total'] for g in d['gaps'] if g['query']==\"$Q\")")"

step "T23.6" "  …strong/weak split is recorded separately"
SPLIT=$(jpython "$REPORT" "(lambda g: f\"{g['probe_all_declined']}/{g['discover_empty']}\")(next(g for g in d['gaps'] if g['query']==\"$Q\"))")
assert_eq "1/2" "$SPLIT"

step "T23.7" "  …score weights the strong signal above the weak (2*1 + 1*2 = 4)"
assert_eq "4" "$(jpython "$REPORT" "next(g['score'] for g in d['gaps'] if g['query']==\"$Q\")")"

# --- Filters
step "T23.8" "?limit=1 returns at most one gap"
LIMITED=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/gaps?limit=1")
N=$(jpython "$LIMITED" "len(d['gaps'])")
[ "$N" -le "1" ] && pass || fail "expected ≤1 gap, got $N"

step "T23.9" "?since in the future yields an empty report"
FUTURE=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/gaps?since=2099-01-01")
assert_eq "0" "$(jpython "$FUTURE" "len(d['gaps'])")"

step "T23.10" "An invalid since is rejected (400)"
STATUS=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/gaps?since=not-a-date")
assert_eq "400" "$STATUS"

# Cleanup — remove the demand_signals this run generated so a repeat run (and the
# collective-wide gap report other tutorials read) starts from a clean slate.
psql_exec -c "DELETE FROM demand_signals WHERE query_text='$Q';" >/dev/null

print_summary
