#!/usr/bin/env bash
# 08 — Notifications (PRD FR30 subset).
# Exercises the notifier projection from interactions and the
# /v1/notifications + mark-seen surface on the gateway (proxied by concierge).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 8 — Notifications  ====================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
SAM_ID="00000000-0000-0000-0000-000000000003"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

step "T8.1" "Notifier service is healthy"
body=$(curl -s --max-time 2 http://localhost:7400/health)
assert_eq "ok" "$(jpath "$body" "['status']" 2>/dev/null || echo missing)"

# ---------------------------------------------------------------------------
# 8A — A new question produces a `question_received` notification for the target

step "T8.2" "Sam asks Kai's agent a fresh question"
ASK=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"Quick favour?\"}}")
QID=$(jpath "$ASK" "['question_id']")
assert_nonempty "$QID"

# Wait (≤10s) for the notifier to project Kai's question_received for THIS
# question. The projection is a two-hop async pipeline (logger drain + notifier
# projection, 500ms each) so a fixed `sleep 2` races it under CI load — poll.
HAS_RECEIVED=$(poll_until 20 "True" \
  notif_present "$KAI_TOKEN" "$CONCIERGE_URL/v1/notifications" "$QID" "question_received")
AFTER_KAI=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/notifications")

# Presence of THIS question's notification, never a count delta: the
# notifications table is shared suite-wide state, so "grew by exactly 1" races
# any concurrent projection (or a human clicking the dev UI mid-run).
step "T8.3" "Kai was notified about THIS question (question_received present)"
assert_eq "True" "$HAS_RECEIVED"

# Select THIS question's notification by subject_id rather than trusting
# notifications[0] — when projection lags, [0] is a stale row from an earlier
# step (the table accumulates across the suite).
step "T8.4" "  …its notification type is question_received"
assert_eq "question_received" "$(select_notif_field "$AFTER_KAI" "$QID" "question_received" "notification_type")"

step "T8.5" "  …carries the question_id"
assert_eq "$QID" "$(select_notif_field "$AFTER_KAI" "$QID" "question_received" "subject_id")"

step "T8.6" "  …preview is the question text"
assert_eq "Quick favour?" "$(select_notif_field "$AFTER_KAI" "$QID" "question_received" "preview")"

step "T8.7" "Sam (asker) sees no new question_received notification"
SAM_NOTIFS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/notifications")
SAM_HAS_THIS=$(jpython "$SAM_NOTIFS" "any(n.get('subject_id')==\"$QID\" and n['notification_type']=='question_received' for n in d)")
assert_eq "False" "$SAM_HAS_THIS"

# ---------------------------------------------------------------------------
# 8B — Answering produces a `question_answered` notification for the asker

step "T8.8" "Kai answers Sam's question → 200"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"On it."}')
assert_eq "200" "$STATUS"

# Poll for Sam's question_answered notification for THIS question.
poll_until 10 "True" \
  notif_present "$SAM_TOKEN" "$CONCIERGE_URL/v1/notifications" "$QID" "question_answered" >/dev/null || true
HAS_ANSWERED=$(poll_until 20 "True" \
  notif_present "$SAM_TOKEN" "$CONCIERGE_URL/v1/notifications" "$QID" "question_answered")
SAM_AFTER=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/notifications")

step "T8.9" "Sam was notified about THIS answer (question_answered present)"
assert_eq "True" "$HAS_ANSWERED"

step "T8.10" "  …notification type is question_answered"
assert_eq "question_answered" "$(select_notif_field "$SAM_AFTER" "$QID" "question_answered" "notification_type")"

step "T8.11" "  …carries the same question_id"
assert_eq "$QID" "$(select_notif_field "$SAM_AFTER" "$QID" "question_answered" "subject_id")"

# ---------------------------------------------------------------------------
# 8C — Mark seen, individually and in bulk

step "T8.12" "Sam marks the most recent notification as seen → 200"
SAM_NEW_ID=$(select_notif_field "$SAM_AFTER" "$QID" "question_answered" "id")
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/notifications/$SAM_NEW_ID/seen" \
  -H "Authorization: Bearer $SAM_TOKEN")
assert_eq "200" "$STATUS"

step "T8.13" "  …marking the same one twice → 404"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/notifications/$SAM_NEW_ID/seen" \
  -H "Authorization: Bearer $SAM_TOKEN")
assert_eq "404" "$STATUS"

step "T8.14" "Noor (someone else) marking Sam's notification → 404 (silent)"
# Ask Sam to make a fresh question so Sam has another unseen one for this test.
ASK2=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"another one\"}}")
QID2=$(jpath "$ASK2" "['question_id']")
curl -s -o /dev/null -X POST "$CONCIERGE_URL/v1/questions/$QID2/answers" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"sure"}'
# Wait for the answer notification, then select Sam's id for QID2 by subject_id.
poll_until 10 "True" \
  notif_present "$SAM_TOKEN" "$CONCIERGE_URL/v1/notifications" "$QID2" "question_answered" >/dev/null || true
SAM_FRESH=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/notifications")
FRESH_ID=$(select_notif_field "$SAM_FRESH" "$QID2" "question_answered" "id")
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/notifications/$FRESH_ID/seen" \
  -H "Authorization: Bearer $NOOR_TOKEN")
assert_eq "404" "$STATUS"

step "T8.15" "Sam marks all remaining notifications as seen → marked_seen > 0"
ALL=$(curl -s -X PUT "$CONCIERGE_URL/v1/notifications/seen" \
  -H "Authorization: Bearer $SAM_TOKEN")
MARKED=$(jpython "$ALL" "d['marked_seen']")
[ "$MARKED" -ge "1" ] && pass || fail "marked_seen = $MARKED"

step "T8.16" "  …subsequent /v1/notifications returns 0 unseen"
EMPTY=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/notifications")
assert_eq "0" "$(jpython "$EMPTY" "len(d)")"

step "T8.17" "  …include_seen=true still shows them"
HISTORICAL=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/notifications?include_seen=true")
HIST_COUNT=$(jpython "$HISTORICAL" "len(d)")
[ "$HIST_COUNT" -gt "0" ] && pass || fail "expected non-zero history, got $HIST_COUNT"

# ---------------------------------------------------------------------------
# 8D — Idempotency: re-running notifier doesn't double-emit

step "T8.18" "Submitting the same question twice does not duplicate notifications"
ASK3=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"once\"}}")
QID3=$(jpath "$ASK3" "['question_id']")
# Wait for the projection to land, then count Kai's notifications for this
# subject_id — should be exactly 1.
poll_until 10 "True" \
  notif_present "$KAI_TOKEN" "$CONCIERGE_URL/v1/notifications?include_seen=true" "$QID3" "question_received" >/dev/null || true
KAI_NOW=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/notifications?include_seen=true")
DUPES=$(jpython "$KAI_NOW" "sum(1 for n in d if n.get('subject_id')==\"$QID3\")")
assert_eq "1" "$DUPES"

print_summary
