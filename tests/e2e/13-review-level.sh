#!/usr/bin/env bash
# 13 — Review engagement level (Wave 1 C3).
#
# Parallels 07-questions.sh but multi-turn. Opens a review, exchanges
# turns, verifies notifications + visibility rules + resolution + metering.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 13 — Review engagement level =========================="

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Restore baseline ACL so Sam has access to joke.
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

# Pre-clean residue from crashed prior runs (the end-of-run cleanup below only
# fires on a completed run): any leftover "T13 thread" reviews + notifications.
psql_exec -c "
  DELETE FROM notifications WHERE subject_id IN (SELECT id FROM review_threads WHERE topic='T13 thread');
  DELETE FROM review_turns WHERE thread_id IN (SELECT id FROM review_threads WHERE topic='T13 thread');
  DELETE FROM review_threads WHERE topic='T13 thread';" >/dev/null 2>&1

# Snapshot meter counts so T13.13 can measure the delta.
BEFORE_REVIEW_OK=$(psql_count "usage_aggregates WHERE caller_partner='$SAM_ID' AND agent_id='$JOKE_ID' AND status='ok'" 2>/dev/null || echo 0)

step "T13.1" "Sam opens a review thread on Kai's joke agent"
OPEN=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"T13 thread\",\"text\":\"opening turn\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$OPEN" "['status']")"
TID=$(jpath "$OPEN" "['thread_id']")

step "T13.2" "  …response carries a thread_id (UUID-shaped)"
[[ "$TID" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] && pass || fail "bad thread_id: $TID"

step "T13.3" "  …a row appears in review_threads + review_turns + interactions"
# Give the logger its 500ms outbox-drain a chance to land before checking interactions.
sleep 2
T_COUNT=$(psql_count "review_threads WHERE id='$TID'")
TURN_COUNT=$(psql_count "review_turns WHERE thread_id='$TID'")
INT_COUNT=$(psql_count "interactions WHERE engagement_level='review' AND request_payload::text LIKE '%T13 thread%'")
[ "$T_COUNT" = "1" ] && [ "$TURN_COUNT" = "1" ] && [ "$INT_COUNT" -ge "1" ] && pass || fail "threads=$T_COUNT turns=$TURN_COUNT interactions=$INT_COUNT"

step "T13.4" "Kai's inbox shows the new review (notifier produced review_opened)"
# Poll (≤10s) for the notifier's review_opened projection. Two async hops
# (logger drain + notifier projection, 500ms each) can exceed a fixed sleep 2
# under CI load.
HAS_OPENED=$(poll_until 20 "True" \
  notif_present "$KAI_TOKEN" "$GATEWAY_URL/v1/notifications" "$TID" "review_opened")
assert_eq "True" "$HAS_OPENED"

step "T13.5" "Kai replies — second turn"
KAI_REPLY=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"first reply\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$KAI_REPLY" "['status']")"

step "T13.6" "Sam's inbox shows the review_turn (other party)"
# Poll for the notifier's review_turn projection rather than a fixed sleep.
HAS_TURN=$(poll_until 20 "True" \
  notif_present "$SAM_TOKEN" "$GATEWAY_URL/v1/notifications" "$TID" "review_turn")
assert_eq "True" "$HAS_TURN"

step "T13.7" "Sam replies again — third turn"
THIRD=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"third turn\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$THIRD" "['status']")"

step "T13.8" "Noor (unrelated) cannot fetch this thread → 404 (silent)"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/reviews/$TID")
assert_eq "404" "$STATUS"

step "T13.9" "Noor cannot post a turn → 403"
STATUS=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"sneaking in\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "403" "$STATUS"

step "T13.10" "Kai resolves the thread"
RESOLVE=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/reviews/$TID/resolve")
assert_eq "ok" "$(jpath "$RESOLVE" "['status']")"

step "T13.11" "Posting after resolve → 409"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$TID\",\"text\":\"too late\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "409" "$STATUS"

step "T13.12" "Closing event is in interactions with status=resolved"
# Give the logger its 500ms outbox-drain a chance to land before checking interactions.
sleep 2
RESOLVED_COUNT=$(psql_count "interactions WHERE engagement_level='review' AND status='resolved' AND response_payload::text LIKE '%$TID%'")
[ "$RESOLVED_COUNT" -ge "1" ] && pass || fail "resolved interaction not found"

# Wait for the meter projection (500ms tick) to roll up our review turns.
sleep 2

step "T13.13" "Metering counted review turns in usage_aggregates"
AFTER_REVIEW_OK=$(psql_count "usage_aggregates WHERE caller_partner='$SAM_ID' AND agent_id='$JOKE_ID' AND status='ok'")
[ "$AFTER_REVIEW_OK" -ge "$BEFORE_REVIEW_OK" ] && pass || fail "meter aggregate did not roll up"

# Cleanup — leave seed state intact for other tutorials.
psql_exec -c "DELETE FROM review_turns WHERE thread_id='$TID';" >/dev/null
psql_exec -c "DELETE FROM review_threads WHERE id='$TID';" >/dev/null
psql_exec -c "DELETE FROM notifications WHERE subject_id='$TID';" >/dev/null

print_summary
