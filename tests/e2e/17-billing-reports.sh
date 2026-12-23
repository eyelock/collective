#!/usr/bin/env bash
# 17 — Billing reports (Wave 3 C6).
#
# Drive a handful of interactions, then test the meter's extended
# /v1/usage endpoint:
#   - group_by=agent/caller/day/week/month/status/collective returns
#     aggregated rows
#   - sums add up correctly
#   - format=csv returns CSV with the right headers
#   - to= filter narrows the date range
#   - unknown group_by returns 400
#   - cost distribution: an Admin policy (registry) drives the meter's
#     /v1/usage/distribution per-Partner split; every Partner can read it via
#     baseline billing:read (#327) — only billing:configure stays admin-only

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 17 — Billing Reports =================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
JOKE_ID="10000000-0000-0000-0000-000000000001"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# Drive 5 interactions: 3 from Kai, 2 from Sam
broker() {
  curl -s -o /dev/null -X POST "$CONCIERGE_URL/v1/concierge/broker" \
    -H "Content-Type: application/json" \
    -H "Authorization: Bearer $1" \
    -d "{\"agent_id\":\"$2\"}"
}
broker "$KAI_TOKEN" "$JOKE_ID"
broker "$KAI_TOKEN" "$JOKE_ID"
broker "$KAI_TOKEN" "$JOKE_ID"
broker "$SAM_TOKEN" "$JOKE_ID"
broker "$SAM_TOKEN" "$JOKE_ID"

# Wait for logger + meter ticks
sleep 2

step "T17.1" "group_by=agent — one row per agent with summed count"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=agent")
GB=$(jpath "$RESP" "['group_by']")
assert_eq "agent" "$GB"

step "T17.2" "  …results includes the joke agent with count >= 5"
COUNT=$(jpython "$RESP" "sum(r['interaction_count'] for r in d['results'] if r['agent_id']=='$JOKE_ID')")
[ "$COUNT" -ge "5" ] && pass || fail "count was $COUNT"

step "T17.3" "group_by=caller — Kai's count >= 3"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=caller")
KAI_COUNT=$(jpython "$RESP" "sum(r['interaction_count'] for r in d['results'] if r['caller_partner']=='$KAI_ID')")
[ "$KAI_COUNT" -ge "3" ] && pass || fail "kai count was $KAI_COUNT"

step "T17.4" "group_by=day — at least today is present"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=day")
DAYS=$(jpython "$RESP" "len(d['results'])")
[ "$DAYS" -ge "1" ] && pass || fail "no day rows"

step "T17.5" "group_by=status — ok rows present"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=status")
OK_COUNT=$(jpython "$RESP" "sum(r['interaction_count'] for r in d['results'] if r['status']=='ok')")
[ "$OK_COUNT" -ge "5" ] && pass || fail "ok count was $OK_COUNT"

step "T17.6" "format=csv with group_by=status returns CSV with status header"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=status&format=csv")
echo "$RESP" | head -1 | grep -q "^status,interaction_count" && pass || fail "first line: $(echo "$RESP" | head -1)"

step "T17.7" "format=csv with no group_by returns granular CSV"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?format=csv")
echo "$RESP" | head -1 | grep -q "^caller_partner,caller_username,agent_id" && pass || fail "first line: $(echo "$RESP" | head -1)"

step "T17.8" "to=yesterday filter narrows to zero (no future interactions)"
TOMORROW=$(date -u -v+1d +%Y-%m-%d 2>/dev/null || date -u -d 'tomorrow' +%Y-%m-%d)
# Use yesterday to ensure we exclude today's rows
YESTERDAY=$(date -u -v-1d +%Y-%m-%d 2>/dev/null || date -u -d 'yesterday' +%Y-%m-%d)
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=day&to=$YESTERDAY")
TODAY_COUNT=$(jpython "$RESP" "sum(r['interaction_count'] for r in d['results'] if r['period_day']>'$YESTERDAY')")
assert_eq "0" "$TODAY_COUNT"

step "T17.9" "Unknown group_by returns 400"
STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=banana")
assert_eq "400" "$STATUS"

step "T17.10" "group_by=week — buckets present, summed count >= 5"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=week")
WK_GB=$(jpath "$RESP" "['group_by']")
assert_eq "week" "$WK_GB"
WK_COUNT=$(jpython "$RESP" "sum(r['interaction_count'] for r in d['results'])")
[ "$WK_COUNT" -ge "5" ] && pass || fail "week total was $WK_COUNT"

step "T17.11" "group_by=month — buckets present, summed count >= 5"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=month")
MO_COUNT=$(jpython "$RESP" "sum(r['interaction_count'] for r in d['results'])")
[ "$MO_COUNT" -ge "5" ] && pass || fail "month total was $MO_COUNT"

step "T17.12" "group_by=collective — single row totalling the tenant, count >= 5"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=collective")
ROWS=$(jpython "$RESP" "len(d['results'])")
assert_eq "1" "$ROWS"
COL_COUNT=$(jpython "$RESP" "d['results'][0]['interaction_count']")
[ "$COL_COUNT" -ge "5" ] && pass || fail "collective total was $COL_COUNT"

step "T17.13" "format=csv with group_by=week returns week_start header"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=week&format=csv")
echo "$RESP" | head -1 | grep -q "^week_start,interaction_count" && pass || fail "first line: $(echo "$RESP" | head -1)"

step "T17.14" "format=csv with group_by=month returns month_start header"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=month&format=csv")
echo "$RESP" | head -1 | grep -q "^month_start,interaction_count" && pass || fail "first line: $(echo "$RESP" | head -1)"

step "T17.15" "format=csv with group_by=collective returns collective_id header"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?group_by=collective&format=csv")
echo "$RESP" | head -1 | grep -q "^collective_id,interaction_count" && pass || fail "first line: $(echo "$RESP" | head -1)"

# --- Cost distribution (FR46, true cost ADR-0118): policy (registry) -> split (meter) ---

step "T17.16" "Admin configures a usage_proportional policy (pass-through markup)"
status=$(http_status -X PUT -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"method":"usage_proportional","markup_multiplier":1.0,"concierge_cost_allocation":"even","currency":"USD"}' \
  "$REGISTRY_URL/v1/billing/policy")
assert_eq "200" "$status"

step "T17.17" "meter /v1/usage/distribution reflects the policy method"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage/distribution")
assert_eq "usage_proportional" "$(jpath "$RESP" "['method']")"

step "T17.18" "distribution totals at least the 5 interactions driven above (the side-by-side volume signal)"
TOTAL=$(jpython "$RESP" "d['total_interactions']")
[ "$TOTAL" -ge "5" ] && pass || fail "total_interactions was $TOTAL"

step "T17.19" "distribution is true-cost shaped: markup_multiplier echoes the policy, the proxy unit_cost is gone (ADR-0118)"
assert_eq "1" "$(jpython "$RESP" "1 if abs(d.get('markup_multiplier',0)-1.0)<1e-9 else 0")"
assert_eq "True" "$(jpython "$RESP" "'unit_cost' not in d")"

step "T17.20" "billed + true cost are summed from the ledger (real money), not counts × a proxy"
assert_eq "1" "$(jpython "$RESP" "1 if ('total_cost' in d and 'total_true_cost' in d and d['total_cost']>=0 and d['total_true_cost']>=0) else 0")"

step "T17.21" "Non-admin Sam CAN read the distribution (200) — billing:read via collective.member (#327)"
status=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$METER_URL/v1/usage/distribution")
assert_eq "200" "$status"

print_summary
