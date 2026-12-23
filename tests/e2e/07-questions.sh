#!/usr/bin/env bash
# 07 — Questions (PRD FR27). The brief, uncompensated, human-to-human
# engagement-spectrum level. Submission via /v1/concierge/broker engagement_level=question,
# Inbox + answer via the dedicated concierge endpoints.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 7 — Questions  ========================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Snapshot baseline counts so deltas are deterministic across runs.
BEFORE_QCOUNT=$(psql_count "questions WHERE asker_partner = '$SAM_ID'")
BEFORE_INBOX=$(psql_count "questions WHERE target_partner = '$KAI_ID' AND status = 'open'")

# ---------------------------------------------------------------------------
# 7A — Submission

step "T7.1" "Sam asks Kai's agent a question via /v1/concierge/broker engagement_level=question"
ASK=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"Can we pair on a CSS bug?\"}}")
assert_eq "ok" "$(jpath "$ASK" "['status']")"

step "T7.2" "  …response carries a question_id (UUID-shaped)"
QID=$(jpath "$ASK" "['question_id']")
echo "$QID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' && pass || fail "got '$QID'"

step "T7.3" "  …questions table grew by exactly 1 for Sam"
AFTER_QCOUNT=$(psql_count "questions WHERE asker_partner = '$SAM_ID'")
assert_eq "1" "$((AFTER_QCOUNT - BEFORE_QCOUNT))"

step "T7.4" "  …submission recorded a question:ok interaction (no agent invocation)"
poll_until 15 "1" psql_count "interactions WHERE caller_partner = '$SAM_ID' AND engagement_level = 'question' AND status = 'ok' AND recorded_at > now() - interval '60 seconds'"
LATEST_STATUS=$(psql_exec -c "
  SELECT engagement_level || ':' || status FROM interactions
  WHERE caller_partner = '$SAM_ID' AND engagement_level = 'question'
  ORDER BY recorded_at DESC LIMIT 1;")
assert_eq "question:ok" "$LATEST_STATUS"

# ---------------------------------------------------------------------------
# 7B — Submission with bad payload

step "T7.5" "Question submission with missing payload.question → 400"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{}}")
assert_eq "400" "$STATUS"

step "T7.6" "Whitespace-only question is rejected"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"   \"}}")
assert_eq "400" "$STATUS"

# ---------------------------------------------------------------------------
# 7C — Inbox visibility (target only)

step "T7.7" "Kai's /v1/inbox shows the new open question"
INBOX=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/inbox")
AFTER_INBOX_API=$(jpython "$INBOX" "len(d['questions'])")
[ "$AFTER_INBOX_API" -ge "1" ] && pass || fail "inbox returned $AFTER_INBOX_API"

step "T7.8" "  …most recent question is from Sam"
ASKER=$(jpath "$INBOX" "['questions'][0]['asker_username']")
assert_eq "sam" "$ASKER"

step "T7.9" "Noor's /v1/inbox does NOT include this question"
NOOR_INBOX=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$CONCIERGE_URL/v1/inbox")
NOOR_HAS=$(jpython "$NOOR_INBOX" "any(q['id']==\"$QID\" for q in d['questions'])")
assert_eq "False" "$NOOR_HAS"

# ---------------------------------------------------------------------------
# 7D — Per-question visibility

step "T7.10" "Sam (asker) can fetch the question"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/questions/$QID")
assert_eq "open" "$(jpath "$RESP" "['status']")"

step "T7.11" "Kai (target) can fetch the question"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/questions/$QID")
assert_eq "open" "$(jpath "$RESP" "['status']")"

step "T7.12" "Noor (unrelated) gets 404 — silent denial, no info leakage"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$CONCIERGE_URL/v1/questions/$QID")
assert_eq "404" "$STATUS"

# ---------------------------------------------------------------------------
# 7E — Answering

step "T7.13" "Sam tries to answer her own question → 403"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"hi"}')
assert_eq "403" "$STATUS"

step "T7.14" "Noor tries to answer Kai's question → 403"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $NOOR_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"hi"}')
assert_eq "403" "$STATUS"

step "T7.15" "Kai answers his own question → 200"
ANSWER_RESP=$(curl -s -o /tmp/ans-body -w "%{http_code}" -X POST "$CONCIERGE_URL/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"Sure — paste the CSS and what you expected."}')
assert_eq "200" "$ANSWER_RESP"

step "T7.16" "  …answering twice returns 409 (already answered)"
STATUS=$(http_status -X POST "$CONCIERGE_URL/v1/questions/$QID/answers" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"answer":"again"}')
assert_eq "409" "$STATUS"

step "T7.17" "Sam fetches the answered question → status=answered, answer populated"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/questions/$QID")
assert_eq "answered" "$(jpath "$RESP" "['status']")"
step "T7.18" "  …answer text is what Kai posted"
ANS=$(jpath "$RESP" "['answer']")
[ "$ANS" = "Sure — paste the CSS and what you expected." ] && pass || fail "got '$ANS'"

step "T7.19" "Kai's /v1/inbox no longer shows the answered question (status='open' only)"
INBOX=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/inbox")
STILL_OPEN=$(jpython "$INBOX" "any(q['id']==\"$QID\" for q in d['questions'])")
assert_eq "False" "$STILL_OPEN"

# ---------------------------------------------------------------------------
# 7F — Answer recorded in the event stream

step "T7.20" "The answer emitted an interaction.executed event"
sleep 1
ANSWERED_COUNT=$(psql_count "interactions WHERE caller_partner = '$KAI_ID' AND engagement_level = 'question' AND status = 'answered' AND recorded_at > now() - interval '30 seconds'")
[ "$ANSWERED_COUNT" -ge "1" ] && pass || fail "no answered event row found"

rm -f /tmp/ans-body
print_summary
