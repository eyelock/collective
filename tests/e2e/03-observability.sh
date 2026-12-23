#!/usr/bin/env bash
# 03 — Observability. Covers the outbox → logger → interactions chain and
#      the meter's projection into usage_aggregates.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 3 — Observability  ====================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
JOKE_ID="10000000-0000-0000-0000-000000000001"
SECRET_ID="10000000-0000-0000-0000-000000000002"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# Snapshot state before the test injects events.
BEFORE_OUTBOX=$(psql_count "outbox_events")
BEFORE_INTERACTIONS=$(psql_count "interactions")
BEFORE_KAI_JOKE=$(psql_exec -c "
  SELECT COALESCE(interaction_count, 0)
  FROM usage_aggregates
  WHERE caller_partner = '$KAI_ID' AND agent_id = '$JOKE_ID' AND status = 'ok' AND period_day = CURRENT_DATE;" \
  | tr -d ' ' || echo 0)
[ -z "$BEFORE_KAI_JOKE" ] && BEFORE_KAI_JOKE=0
BEFORE_SAM_DENIED=$(psql_exec -c "
  SELECT COALESCE(interaction_count, 0)
  FROM usage_aggregates
  WHERE caller_partner = '$SAM_ID' AND agent_id = '$SECRET_ID' AND status = 'denied:open deny' AND period_day = CURRENT_DATE;" \
  | tr -d ' ' || echo 0)
[ -z "$BEFORE_SAM_DENIED" ] && BEFORE_SAM_DENIED=0
TEST_START=$(date -u +"%Y-%m-%d %H:%M:%S")

# Drive 3 interactions: Kai→joke (ok), Kai→joke (ok), Sam→secret (denied).
broker() {
  curl -s -o /dev/null -X POST "$CONCIERGE_URL/v1/concierge/broker" \
    -H "Content-Type: application/json" \
    -H "Authorization: Bearer $1" \
    -d "{\"agent_id\":\"$2\"}"
}
broker "$KAI_TOKEN" "$JOKE_ID"
broker "$KAI_TOKEN" "$JOKE_ID"
broker "$SAM_TOKEN" "$SECRET_ID"

poll_until 15 "3" psql_count "interactions WHERE recorded_at >= '$TEST_START'"

# ---------------------------------------------------------------------------

step "T3.1" "outbox grew by exactly 3 events"
AFTER_OUTBOX=$(psql_count "outbox_events")
assert_eq "3" "$((AFTER_OUTBOX - BEFORE_OUTBOX))"

step "T3.2" "interactions grew by exactly 3 (logger drained the outbox)"
AFTER_INTERACTIONS=$(psql_count "interactions")
assert_eq "3" "$((AFTER_INTERACTIONS - BEFORE_INTERACTIONS))"

step "T3.3" "every newly-emitted outbox event was processed"
PENDING=$(psql_count "outbox_events WHERE processed_at IS NULL AND created_at >= '$TEST_START'")
assert_eq "0" "$PENDING"

step "T3.4" "every interaction has an engagement_level tag (PRD: engagement spectrum from day one)"
UNTAGGED=$(psql_count "interactions WHERE engagement_level IS NULL")
assert_eq "0" "$UNTAGGED"

step "T3.5" "meter checkpoint advanced into the window of these interactions"
CHECKPOINT_AHEAD=$(psql_exec -c "
  SELECT CASE WHEN mc.last_recorded_at >= max_i.r THEN 'yes' ELSE 'no' END
  FROM (SELECT last_recorded_at FROM meter_checkpoint WHERE consumer = 'meter') mc,
       (SELECT MAX(recorded_at) AS r FROM interactions) max_i;")
assert_eq "yes" "$CHECKPOINT_AHEAD"

step "T3.6" "usage_aggregates(kai, joke, ok) grew by exactly 2"
AFTER_KAI_JOKE=$(psql_exec -c "
  SELECT interaction_count
  FROM usage_aggregates
  WHERE caller_partner = '$KAI_ID' AND agent_id = '$JOKE_ID' AND status = 'ok' AND period_day = CURRENT_DATE;" \
  | tr -d ' ')
assert_eq "2" "$((AFTER_KAI_JOKE - BEFORE_KAI_JOKE))"

step "T3.7" "usage_aggregates(sam, secret, denied) grew by exactly 1"
AFTER_SAM_DENIED=$(psql_exec -c "
  SELECT interaction_count
  FROM usage_aggregates
  WHERE caller_partner = '$SAM_ID' AND agent_id = '$SECRET_ID' AND status = 'denied:open deny' AND period_day = CURRENT_DATE;" \
  | tr -d ' ')
assert_eq "1" "$((AFTER_SAM_DENIED - BEFORE_SAM_DENIED))"

# ---------------------------------------------------------------------------

step "T3.8" "meter /v1/usage?partner=KAI returns Kai-only buckets"
ROWS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?partner=$KAI_ID")
ALL_KAI=$(jpython "$ROWS" "all(r['caller_username']=='kai' for r in d['results'])")
assert_eq "True" "$ALL_KAI"

step "T3.9" "meter /v1/usage?status=denied:open%20deny includes Sam's denial"
DENIED=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$METER_URL/v1/usage?status=denied:open%20deny")
HAS_SAM=$(jpython "$DENIED" "any(r['caller_username']=='sam' and r['agent_name']=='tell-me-a-secret' for r in d['results'])")
assert_eq "True" "$HAS_SAM"

print_summary
