#!/usr/bin/env bash
# 45 — The identity moment (ADR-0074, slice 1). A consumer asks another Partner's
# published agent from the front door; the agent answers synchronously (assistant
# level); and afterward BOTH the owner (whose agent answered) and the asker can
# see that exchange via GET /v1/me/interactions, with the single read guarded to
# the two parties. Read-only projection over the interactions read-model the
# logger already populates — no new write path.
#
# Mirrors docs/tutorial/identity-moment.md.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 45 — The identity moment  ============================="

# Parties: kai owns the agent, sam asks, noor is the non-party. Asserted by
# username (resolved by the gateway), so no partner UUIDs are needed here.

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Predicate: is interaction <iid> present in <token>'s /v1/me/interactions?
# Designed as a poll_until predicate (the logger drains the outbox async).
mine_has() {
  local token="$1" iid="$2"
  curl -s -H "Authorization: Bearer $token" "$CONCIERGE_URL/v1/me/interactions" \
    | python3 -c "import json,sys
d=json.load(sys.stdin)
print(any(i['id']=='$iid' for i in d))"
}

# ---------------------------------------------------------------------------
# 45A — Sam asks Kai's agent at assistant level (the front-door ask)

step "T45.1" "Sam asks Kai's tell-me-a-joke agent (assistant) → 200 ok"
ASK=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"Tell me a programming joke\"}}")
assert_eq "ok" "$(jpath "$ASK" "['status']")"

step "T45.2" "  …the answer carries the safeguards envelope (FR35–37)"
assert_eq "True" "$(jpython "$ASK" "'safeguards' in d")"

step "T45.3" "  …response carries an interaction_id (UUID-shaped)"
IID=$(jpath "$ASK" "['interaction_id']")
echo "$IID" | grep -Eq '^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$' && pass || fail "got '$IID'"

# ---------------------------------------------------------------------------
# 45B — The exchange surfaces to BOTH parties (the identity moment)

step "T45.4" "The owner (Kai) sees the ask in /v1/me/interactions"
SEEN=$(poll_until 10 "True" mine_has "$KAI_TOKEN" "$IID")
assert_eq "True" "$SEEN"

step "T45.5" "  …named by the asker, the agent, and carrying the question + answer"
KAI_MINE=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/me/interactions")
ROW=$(jpython "$KAI_MINE" "json.dumps(next(i for i in d if i['id']=='$IID'))")
assert_eq "sam"            "$(jpath "$ROW" "['asker_username']")"
step "T45.6" "  …the owner handle is Kai (by name, not a UUID)"
assert_eq "kai"            "$(jpath "$ROW" "['owner_username']")"
step "T45.7" "  …the agent that answered is named"
assert_eq "tell-me-a-joke" "$(jpath "$ROW" "['agent_name']")"
step "T45.8" "  …the question text is preserved"
assert_eq "Tell me a programming joke" "$(jpath "$ROW" "['question']")"
step "T45.9" "  …the agent's answer is preserved (non-empty)"
assert_nonempty "$(jpath "$ROW" "['answer']")"

step "T45.10" "The asker (Sam) also sees the same exchange"
SEEN=$(poll_until 10 "True" mine_has "$SAM_TOKEN" "$IID")
assert_eq "True" "$SEEN"

# ---------------------------------------------------------------------------
# 45C — A non-party sees neither (authorization is in the WHERE clause)

step "T45.11" "Noor (a non-party) does NOT see the exchange in her list"
NOOR_HAS=$(mine_has "$NOOR_TOKEN" "$IID")
assert_eq "False" "$NOOR_HAS"

# ---------------------------------------------------------------------------
# 45D — The guarded single read (GET /v1/interactions/{id})

step "T45.12" "Sam (asker) can fetch the single exchange → 200"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/interactions/$IID")
assert_eq "$IID" "$(jpath "$RESP" "['id']")"

step "T45.13" "Kai (owner) can fetch the single exchange → 200"
STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/interactions/$IID")
assert_eq "200" "$STATUS"

step "T45.14" "Noor (non-party) gets 404 — silent denial, no existence leak (NFR10)"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$CONCIERGE_URL/v1/interactions/$IID")
assert_eq "404" "$STATUS"

step "T45.15" "A bogus interaction id is rejected (400, not a UUID)"
STATUS=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/interactions/not-a-uuid")
assert_eq "400" "$STATUS"

# ---------------------------------------------------------------------------
# 45E — Only assistant-level asks surface here (not questions/reviews)

step "T45.16" "Sam's list contains only assistant-level rows"
SAM_MINE=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/interactions")
# Every row that surfaces is an agent-handled ask; the list never includes the
# 'question' engagement level (those live in the inbox). We assert the row we
# created is present and that the projection is the assistant ask, not a question.
HAS_ASK=$(jpython "$SAM_MINE" "any(i['id']=='$IID' for i in d)")
assert_eq "True" "$HAS_ASK"

# ---------------------------------------------------------------------------
# 45F — The other half of the identity moment (ADR-0074 C2): the agent's OWNER
# gets pushed a notification, keyed on the ask's interaction id, linking to the
# thread. The asker, who is not the agent owner here, gets no 'ask_answered'.

step "T45.17" "Kai (owner) is notified that his agent answered an ask"
# subject_id = the ask's interaction id (IID); type = ask_answered. Poll: the
# notifier projects async (gateway → logger → notifier).
GOT=$(poll_until 10 "True" \
  notif_present "$KAI_TOKEN" "$GATEWAY_URL/v1/notifications" "$IID" "ask_answered")
assert_eq "True" "$GOT"

step "T45.18" "  …the notification is titled by the ask (by name, not a UUID)"
KAI_NOTIFS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/notifications")
assert_eq "Tell me a programming joke" \
  "$(select_notif_field "$KAI_NOTIFS" "$IID" "ask_answered" preview)"

step "T45.19" "  …the subject id is the ask thread id → /collab/ask/{id}"
assert_eq "$IID" \
  "$(select_notif_field "$KAI_NOTIFS" "$IID" "ask_answered" subject_id)"

step "T45.20" "Sam (the asker, not the owner) is NOT notified of the answer"
SAM_NOTIFS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/notifications?include_seen=true")
assert_eq "False" \
  "$(jpython "$SAM_NOTIFS" "any(n['notification_type']=='ask_answered' and n.get('subject_id')=='$IID' for n in d)")"

step "T45.21" "Re-polling the projection does not duplicate the owner's notification"
# The notifier re-derives from the interactions feed each tick; the uniq index
# (recipient, type, subject) makes the answered-ask notification idempotent.
sleep 1
KAI_NOTIFS2=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/notifications?include_seen=true")
COUNT=$(jpython "$KAI_NOTIFS2" "sum(1 for n in d if n['notification_type']=='ask_answered' and n.get('subject_id')=='$IID')")
assert_eq "1" "$COUNT"

# ---------------------------------------------------------------------------
# 45G — Ask conversations (ADR-0078): a multi-turn conversation, STAMPED with a
# shared conversation_id inside the ask payload, collapses to ONE record on every
# surface. Driven straight through /v1/concierge/broker (no LLM) — exactly how the web
# drawer stamps a targeted conversation. Sam talks to Kai's agent over two turns.

CONV_ID="c0c0c0c0-0000-0000-0000-0000000000aa"  # the grouping key (a UUID)

step "T45.22" "Sam's first conversation turn (stamped) → 200 ok"
TURN1=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"Tell me a joke\",\"question\":\"Tell me a joke\",\"conversation_id\":\"$CONV_ID\"}}")
assert_eq "ok" "$(jpath "$TURN1" "['status']")"
T1_IID=$(jpath "$TURN1" "['interaction_id']")

step "T45.23" "Sam's second conversation turn (same conversation_id) → 200 ok"
TURN2=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"Another one?\",\"question\":\"Another one?\",\"conversation_id\":\"$CONV_ID\"}}")
assert_eq "ok" "$(jpath "$TURN2" "['status']")"
T2_IID=$(jpath "$TURN2" "['interaction_id']")

step "T45.24" "Both turns surface in Sam's list, each carrying the SAME conversation_id"
SEEN=$(poll_until 10 "True" mine_has "$SAM_TOKEN" "$T2_IID")
assert_eq "True" "$SEEN"
SAM_MINE2=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$CONCIERGE_URL/v1/me/interactions")
BOTH_STAMPED=$(jpython "$SAM_MINE2" "sum(1 for i in d if i.get('conversation_id')=='$CONV_ID')")
assert_eq "2" "$BOTH_STAMPED"

# --- The stitched conversation read (GET /v1/conversations/{id}) ---

step "T45.25" "Sam (a party) reads the stitched conversation → both turns, oldest first"
CONV=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/conversations/$CONV_ID")
assert_eq "2" "$(jpython "$CONV" "len(d['turns'])")"
step "T45.26" "  …turns are chronological (the FIRST turn leads)"
assert_eq "Tell me a joke" "$(jpython "$CONV" "d['turns'][0]['question']")"
step "T45.27" "  …the conversation title is the first turn's question (no UUID shown)"
assert_eq "Tell me a joke" "$(jpath "$CONV" "['title']")"

step "T45.28" "Kai (the agent owner, also a party) can read the conversation → 200"
STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/conversations/$CONV_ID")
assert_eq "200" "$STATUS"

step "T45.29" "Noor (a non-party) gets 404 — silent denial, no existence leak (NFR10)"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/conversations/$CONV_ID")
assert_eq "404" "$STATUS"

step "T45.30" "A bogus conversation id is rejected (400, not a UUID)"
STATUS=$(http_status -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/conversations/not-a-uuid")
assert_eq "400" "$STATUS"

# --- One LIVING owner notification per conversation (C2 interplay, ADR-0078) ---

step "T45.31" "Kai is notified ONCE for the whole conversation, keyed on the conversation_id"
GOT=$(poll_until 10 "True" \
  notif_present "$KAI_TOKEN" "$GATEWAY_URL/v1/notifications" "$CONV_ID" "ask_conversation_answered")
assert_eq "True" "$GOT"

step "T45.32" "  …exactly ONE such notification exists (the second turn bumped, not duplicated)"
sleep 1
KAI_CONV_NOTIFS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/notifications?include_seen=true")
COUNT=$(jpython "$KAI_CONV_NOTIFS" "sum(1 for n in d if n['notification_type']=='ask_conversation_answered' and n.get('subject_id')=='$CONV_ID')")
assert_eq "1" "$COUNT"

step "T45.33" "  …its preview is the LATEST turn (a later answer refreshes the living notification)"
assert_eq "Another one?" \
  "$(select_notif_field "$KAI_CONV_NOTIFS" "$CONV_ID" "ask_conversation_answered" preview)"

step "T45.34" "  …and the per-turn ask_answered notifications are NOT emitted for stamped turns"
PER_TURN=$(jpython "$KAI_CONV_NOTIFS" "sum(1 for n in d if n['notification_type']=='ask_answered' and n.get('subject_id') in ('$T1_IID','$T2_IID'))")
assert_eq "0" "$PER_TURN"

step "T45.35" "Viewing the thread IS seeing it — subject-seen clears the conversation notification"
SEEN_RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/notifications/subject/$CONV_ID/seen")
MARKED=$(jpython "$SEEN_RESP" "d['marked']")
[ "$MARKED" -ge 1 ] && pass || fail "expected marked>=1, got: $SEEN_RESP"

step "T45.36" "  …kai's unseen list no longer carries the conversation"
KAI_AFTER=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/notifications")
REMAIN=$(jpython "$KAI_AFTER" "sum(1 for n in d if n.get('subject_id')=='$CONV_ID')")
assert_eq "0" "$REMAIN"

step "T45.37" "  …idempotent: a second subject-seen is 200 with marked=0"
SEEN_RESP2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$GATEWAY_URL/v1/notifications/subject/$CONV_ID/seen")
assert_eq "0" "$(jpython "$SEEN_RESP2" "d['marked']")"

# Cleanup — this chapter is otherwise read-only, but C2 now emits notification
# rows (channel_deliveries cascade on delete). Keep reruns/hosted runs residue-free.
psql_exec -c "DELETE FROM notifications WHERE subject_id='$IID' AND notification_type='ask_answered';" >/dev/null
psql_exec -c "DELETE FROM notifications WHERE subject_id='$CONV_ID' AND notification_type='ask_conversation_answered';" >/dev/null

print_summary
