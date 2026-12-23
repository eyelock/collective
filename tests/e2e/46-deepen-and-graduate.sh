#!/usr/bin/env bash
# 46 — Deepen and graduate (ADR-0074, slices 2–3). The casual ask deepens IN
# PLACE: Sam reads his agent answer, isn't sure, and CONTINUES IT WITH THE HUMAN
# (agent→human handoff) — a review opens, linked back to the ask, and a handoff
# transition is recorded. Kai then PROPOSES A CONSULTANCY from that thread; Sam
# ACCEPTS — the free→paid boundary, recorded as a depth transition. Every
# deepening is a fact in the transition log; the transitions read returns the
# chain for each rung; a non-party sees an empty list.
#
# The same collaboration, dials turned — not linked children. The transition log
# is the spine billing and recognition hang off (the agent's rung free, the
# human's paid rung billing from the mark forward).
#
# Mirrors docs/tutorial/deepen-and-graduate.md. Reads are gateway-direct
# ($GATEWAY_URL), like chapter 34; the ask is brokered ($CONCIERGE_URL), like 45.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 46 — Deepen and graduate  ============================"

KAI_ID="00000000-0000-0000-0000-000000000001"   # owns the agent (the human)
SAM_ID="00000000-0000-0000-0000-000000000003"   # the asker / client
# Parties asserted by username (resolved by the gateway) where possible.

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

# ADR-0095: the fixed-UUID joke row is a collective TEMPLATE now — owner
# semantics (override, inbox routing, approval, withdrawal) live on KAI'S
# OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Teardown — remove THIS chapter's rungs (asks, reviews, consultancy, their
# transitions + notifications), scoped to the exact topics/questions it mints.
# Run before AND after, so a crashed run can't pollute kai's dev dashboard with
# accumulating "Seating plan advisory" rows. Turns cascade with their parents.
cleanup_46() {
  psql_exec -c "
    DELETE FROM collaboration_transitions WHERE
         (from_kind='ask' AND from_id IN (SELECT outbox_id::text FROM interactions WHERE request_payload->>'query' IN ('How should I lay out chairs in a 6m room?','And what about round tables?')))
      OR (from_kind='review' AND from_id IN (SELECT id::text FROM review_threads WHERE topic IN ('Seating plan follow-up','Following up on round tables')))
      OR (to_kind='review' AND to_id IN (SELECT id::text FROM review_threads WHERE topic IN ('Seating plan follow-up','Following up on round tables')))
      OR (to_kind='consultancy' AND to_id IN (SELECT id::text FROM consultancy_engagements WHERE topic='Seating plan advisory'));
    DELETE FROM notifications WHERE subject_id IN (
        SELECT id FROM review_threads WHERE topic IN ('Seating plan follow-up','Following up on round tables')
        UNION SELECT id FROM consultancy_engagements WHERE topic='Seating plan advisory');
    DELETE FROM consultancy_engagements WHERE topic='Seating plan advisory';
    DELETE FROM review_threads WHERE topic IN ('Seating plan follow-up','Following up on round tables');
    DELETE FROM interactions WHERE request_payload->>'query' IN ('How should I lay out chairs in a 6m room?','And what about round tables?');
  " >/dev/null 2>&1
}
cleanup_46

# Predicate: is interaction <iid> present in <token>'s /v1/me/interactions?
# (poll_until predicate — the logger drains the outbox async.)
mine_has() {
  local token="$1" iid="$2"
  curl -s -H "Authorization: Bearer $token" "$GATEWAY_URL/v1/me/interactions" \
    | python3 -c "import json,sys
d=json.load(sys.stdin)
print(any(i['id']=='$iid' for i in d))"
}

# Predicate: does <token>'s transitions read for <kind>/<id> contain an edge with
# the given dial? (poll_until predicate — the transition is logged inside the
# action, but the action itself is brokered/async on some paths.)
has_dial() {
  local token="$1" kind="$2" id="$3" dial="$4"
  curl -s -H "Authorization: Bearer $token" "$GATEWAY_URL/v1/collab/$kind/$id/transitions" \
    | python3 -c "import json,sys
d=json.load(sys.stdin)
print(any(t['dial']=='$dial' for t in d.get('transitions',[])))"
}

# ---------------------------------------------------------------------------
# 46A — Sam asks Kai's agent (the lightest rung; same as chapter 45)

step "T46.1" "Sam asks Kai's tell-me-a-joke agent (assistant) → 200 ok"
ASK=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"How should I lay out chairs in a 6m room?\"}}")
assert_eq "ok" "$(jpath "$ASK" "['status']")"
IID=$(jpath "$ASK" "['interaction_id']")

step "T46.2" "  …the ask surfaces in Sam's stream-backing read once the logger drains"
SEEN=$(poll_until 10 "True" mine_has "$SAM_TOKEN" "$IID")
assert_eq "True" "$SEEN"

# ---------------------------------------------------------------------------
# 46B — Sam isn't sure: he CONTINUES IT WITH THE HUMAN (agent→human handoff)
# The review opens on the same agent, linked back to the ask (source_kind=ask).
# The gateway verifies Sam IS the ask's asker and records the handler transition.

step "T46.3" "Sam continues the ask with Kai → a review opens (source-linked)"
HANDOFF=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"Seating plan follow-up\",\"text\":\"I'm not sure this covers aisle widths.\",\"source_kind\":\"ask\",\"source_id\":\"$IID\"}}" \
  "$GATEWAY_URL/v1/interactions")
REV_ID=$(jpath "$HANDOFF" "['thread_id']")
assert_eq "ok" "$(jpath "$HANDOFF" "['status']")"

step "T46.4" "  …a non-asker may NOT continue someone else's ask → 404 (deny-as-absent)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"x\",\"text\":\"y\",\"source_kind\":\"ask\",\"source_id\":\"$IID\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "404" "$STATUS"

step "T46.5" "  …the handler transition (ask→review, agent→human) is recorded on the ask"
HAS=$(poll_until 10 "True" has_dial "$SAM_TOKEN" "ask" "$IID" "handler")
assert_eq "True" "$HAS"

step "T46.6" "  …the review's target is Kai (the ask's owner), by name"
REV=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/reviews/$REV_ID")
assert_eq "kai" "$(jpath "$REV" "['target_username']")"

step "T46.7" "  …the superseded ask is HIDDEN from Sam's stream-backing read (deepest rung wins)"
GONE=$(poll_until 10 "False" mine_has "$SAM_TOKEN" "$IID")
assert_eq "False" "$GONE"

step "T46.8" "  …but the ask is still openable, and its detail names the review it became"
EDGES=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/collab/ask/$IID/transitions")
assert_eq "$REV_ID" "$(jpython "$EDGES" "next(t['to_id'] for t in d['transitions'] if t['dial']=='handler')")"

# ---------------------------------------------------------------------------
# 46B′ — The dial turns from the OTHER side too (owner step-in): Kai reads what
# his agent answered and steps in himself — the review's target is the ASKER.

step "T46.8b" "Sam asks again (a fresh ask for the owner to step into)"
ASK2=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"And what about round tables?\"}}")
assert_eq "ok" "$(jpath "$ASK2" "['status']")"
IID2=$(jpath "$ASK2" "['interaction_id']")
SEEN2=$(poll_until 10 "True" mine_has "$SAM_TOKEN" "$IID2")
assert_eq "True" "$SEEN2"

step "T46.8c" "Kai (the OWNER) steps in → a review opens with SAM as the target"
STEPIN=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"Following up on round tables\",\"text\":\"Saw my agent's answer - checking in personally.\",\"source_kind\":\"ask\",\"source_id\":\"$IID2\"}}" \
  "$GATEWAY_URL/v1/interactions")
REV2_ID=$(jpath "$STEPIN" "['thread_id']")
assert_eq "ok" "$(jpath "$STEPIN" "['status']")"
REV2=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/reviews/$REV2_ID")
assert_eq "sam" "$(jpath "$REV2" "['target_username']")"

step "T46.8d" "  …the handler transition attributes the step-in to Kai (the owner)"
HAS2=$(poll_until 10 "True" has_dial "$KAI_TOKEN" "ask" "$IID2" "handler")
assert_eq "True" "$HAS2"
EDGES2=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/collab/ask/$IID2/transitions")
assert_eq "$KAI_ID" "$(jpython "$EDGES2" "next(t['actor_id'] for t in d['transitions'] if t['dial']=='handler')")"

# ---------------------------------------------------------------------------
# 46C — Graduate to a paid consultancy. Kai (the agent owner / provider) proposes
# from the thread with source_kind=review; the propose itself is visible intent
# and gets NO transition (accept is the boundary).

step "T46.9" "Kai proposes a consultancy FROM the review thread (source-linked)"
PROPOSE=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"Seating plan advisory\",\"scope\":\"Full layout + capacity check\",\"source_kind\":\"review\",\"source_id\":\"$REV_ID\"}}" \
  "$GATEWAY_URL/v1/interactions")
EID=$(jpath "$PROPOSE" "['engagement_id']")
assert_eq "ok" "$(jpath "$PROPOSE" "['status']")"

step "T46.10" "  …propose alone records NO depth transition (accept is the boundary)"
NOPE=$(has_dial "$SAM_TOKEN" "review" "$REV_ID" "depth")
assert_eq "False" "$NOPE"

step "T46.11" "Sam ACCEPTS the consultancy → 200 ok"
ACCEPT=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/accept")
assert_eq "ok" "$(jpath "$ACCEPT" "['status']")"

step "T46.11b" "  …the free→paid depth transition is recorded on accept"
HAS=$(poll_until 10 "True" has_dial "$SAM_TOKEN" "review" "$REV_ID" "depth")
assert_eq "True" "$HAS"

step "T46.11c" "  …the superseded review is FROZEN at the API: a new turn on it → 409 (Phase-5 C4)"
# The web tier hides the reply box (#130); the gateway must also reject the turn,
# so a raw API/CLI client can't land work on a rung nobody is watching.
FROZEN=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"thread_id\":\"$REV_ID\",\"text\":\"one more thing\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "409" "$FROZEN"

step "T46.11d" "  …the superseded ask is FROZEN at the API: a second continuation → 409 (Phase-5 C4)"
# A party may not open a second review from an ask that already has one — that
# would fork the chain. The gateway must reject this even via raw API/CLI.
FROZEN2=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"Yet another follow-up\",\"text\":\"one more\",\"source_kind\":\"ask\",\"source_id\":\"$IID\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "409" "$FROZEN2"

step "T46.11e" "  …the superseded review is FROZEN at the API: a second graduation propose → 409 (Phase-5 C4)"
# A review that already graduated to a consultancy cannot source another one.
FROZEN3=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"Seating plan advisory II\",\"scope\":\"Encore\",\"source_kind\":\"review\",\"source_id\":\"$REV_ID\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "409" "$FROZEN3"

step "T46.12" "  …re-accepting does not double-write the transition (idempotent)"
# The second accept is a no-op (engagement already 'accepted' → 409), and even if
# replayed, the depth edge stays single.
curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/accept" > /dev/null
CON_EDGES=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/collab/consultancy/$EID/transitions")
DEPTH_N=$(jpython "$CON_EDGES" "sum(1 for t in d['transitions'] if t['dial']=='depth')")
assert_eq "1" "$DEPTH_N"

# ---------------------------------------------------------------------------
# 46D — The chain reads back from every rung; a non-party sees nothing.

step "T46.13" "The review rung sees BOTH edges (handler in, depth out) — the 2-edge chain"
REV_EDGES=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/collab/review/$REV_ID/transitions")
N=$(jpython "$REV_EDGES" "len(d['transitions'])")
assert_eq "2" "$N"

step "T46.14" "  …the consultancy rung names the review it graduated from"
assert_eq "$REV_ID" "$(jpython "$CON_EDGES" "next(t['from_id'] for t in d['transitions'] if t['dial']=='depth')")"

step "T46.15" "  …the depth edge attributes the dial to the accepter (Sam) as a partner"
ACTOR_KIND=$(jpython "$CON_EDGES" "next(t['actor_kind'] for t in d['transitions'] if t['dial']=='depth')")
assert_eq "partner" "$ACTOR_KIND"

step "T46.16" "A non-party (Noor) sees an EMPTY transitions list for the review (deny-as-absent)"
NOOR_EDGES=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/collab/review/$REV_ID/transitions")
assert_eq "0" "$(jpython "$NOOR_EDGES" "len(d['transitions'])")"

step "T46.17" "  …and the superseded review is HIDDEN from Kai's stream inbox (consultancy rung wins)"
# Kai is the review's target, so the review WOULD show in his inbox — except it
# has graduated (a depth-transition out), so the inbox-backed read drops it.
KAI_INBOX=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/inbox")
HAS_REV=$(jpython "$KAI_INBOX" "any(r.get('thread_id')=='$REV_ID' for r in d.get('reviews',[]))")
assert_eq "False" "$HAS_REV"

cleanup_46

print_summary
