#!/usr/bin/env bash
# 36 — Interaction history deletion (FR76, ADR-0057).
#
# Sam makes an interaction, then submits a deletion request. Verifies:
# the request is created as pending, the worker processes it (status →
# completed), the interactions and usage_aggregates rows are gone, the
# outbox_events that backed those interactions are gone, and downstream
# copies — notifications keyed on the erased events and approval-gate
# pending_interactions rows — are purged with them.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 36 — Interaction history deletion (FR76) ====================="

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Ensure the joke agent is open.
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

step "T36.1" "Sam makes an interaction so there is history to delete"
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"text\":\"hello\"}}" \
  "$GATEWAY_URL/v1/interactions" > /dev/null
sleep 2

PRE_COUNT=$(psql_count "interactions WHERE caller_partner='$SAM_ID'")
[ "$PRE_COUNT" -ge 1 ] && pass || fail "expected at least 1 interaction before delete, got $PRE_COUNT"

# Capture one backing outbox event and stage the downstream copies the purge
# must reach: a notification keyed on that event (the shape the notifier
# projects for questions/asks) and an approval-gate pending_interactions row
# carrying Sam's payload verbatim (ADR-0054).
OUTBOX_ID=$(psql_exec -c "SELECT outbox_id FROM interactions WHERE caller_partner='$SAM_ID' LIMIT 1;" | tr -d ' ')
[ -n "$OUTBOX_ID" ] || fail "could not capture a backing outbox id"
psql_exec -c "INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
  SELECT id, 'partner', '$KAI_ID', 'question_received', '$OUTBOX_ID', 'hello' FROM collectives WHERE slug='c0'
  ON CONFLICT DO NOTHING;" > /dev/null
PENDING_ID=$(psql_exec -c "INSERT INTO pending_interactions
    (collective_id, agent_id, agent_name, caller_partner, owner_partner, engagement_level, request_payload, agent_snapshot)
  SELECT id, '$JOKE_ID', 'tell-me-a-joke', '$SAM_ID', '$KAI_ID', 'assistant', '{\"text\":\"hello\"}', '{}'
  FROM collectives WHERE slug='c0' RETURNING id;" | head -1 | tr -d ' ')
[ -n "$PENDING_ID" ] || fail "could not stage a pending_interactions row"

step "T36.2" "Sam submits a deletion request"
RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" -d '{"scope":"interaction_history"}' \
  "$REGISTRY_URL/v1/partners/sam/deletion-requests")
assert_eq "pending" "$(jpath "$RESP" "['status']")"
REQ_ID=$(jpath "$RESP" "['id']")

step "T36.3" "The request appears in the list"
LIST=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/deletion-requests")
NR=$(jpython "$LIST" "len(d['requests'])")
[ "$NR" -ge 1 ] && pass || fail "expected at least one request in list"

step "T36.4" "Worker processes the request — status becomes completed"
status_is_completed() {
  S=$(psql_exec -c "SELECT status FROM deletion_requests WHERE id='$REQ_ID';" | tr -d ' ')
  [ "$S" = "completed" ] && echo true || echo false
}
GOT=$(poll_until 30 "true" status_is_completed)
assert_eq "true" "$GOT"

step "T36.5" "Sam's interactions are gone"
POST_INT=$(psql_count "interactions WHERE caller_partner='$SAM_ID'")
assert_eq "0" "$POST_INT"

step "T36.6" "Sam's usage_aggregates are gone"
POST_AGG=$(psql_count "usage_aggregates WHERE caller_partner='$SAM_ID'")
assert_eq "0" "$POST_AGG"

step "T36.7" "The backing outbox event is gone"
POST_OUTBOX=$(psql_count "outbox_events WHERE id='$OUTBOX_ID'")
assert_eq "0" "$POST_OUTBOX"

step "T36.8" "Notifications keyed on the erased event are gone"
POST_NOTIF=$(psql_count "notifications WHERE subject_id='$OUTBOX_ID'::uuid")
assert_eq "0" "$POST_NOTIF"

step "T36.9" "Sam's approval-gate pending_interactions row is gone"
POST_PENDING=$(psql_count "pending_interactions WHERE id='$PENDING_ID'")
assert_eq "0" "$POST_PENDING"

step "T36.10" "The request records a non-zero deleted_count"
DEL_COUNT=$(psql_exec -c "SELECT deleted_count FROM deletion_requests WHERE id='$REQ_ID';" | tr -d ' ')
[ "$DEL_COUNT" -ge 1 ] && pass || fail "expected deleted_count >= 1, got $DEL_COUNT"

# Cleanup
psql_exec -c "DELETE FROM deletion_requests WHERE id='$REQ_ID';" >/dev/null

print_summary
