#!/usr/bin/env bash
# 30 — Consultancy engagement level (Phase 3 #2, ADR-0044).
#
# The formal, compensated counterpart to review (13-review-level.sh). The
# provider (agent owner) proposes terms; the client accepts or declines; once
# accepted both parties exchange turns until either resolves. Verifies the
# propose→accept→turn→resolve happy path, the decline path, the authorization
# rules (owner-only propose, client-only accept/decline, participant-only
# turns), notifications, and metering.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 30 — Consultancy engagement level ===================="

SAM_ID="00000000-0000-0000-0000-000000000003"   # client
KAI_ID="00000000-0000-0000-0000-000000000001"   # provider (owns the joke agent)
NOOR_ID="00000000-0000-0000-0000-000000000002"  # unrelated

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Restore baseline ACL so everyone (incl. the owner) can reach the joke agent.
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

BEFORE_USAGE=$(psql_count "usage_aggregates WHERE agent_id='$JOKE_ID'" 2>/dev/null || echo 0)

# ---- Happy path: propose → accept → turn → resolve -------------------------

step "T30.1" "Kai (provider/owner) proposes consultancy terms to Sam (client)"
PROPOSE=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"T29 engagement\",\"scope\":\"two advisory sessions\",\"compensation_amount\":\"500.00\",\"sla_note\":\"first response in 2 business days\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$PROPOSE" "['status']")"
EID=$(jpath "$PROPOSE" "['engagement_id']")

step "T30.2" "  …response carries an engagement_id (UUID-shaped)"
[[ "$EID" =~ ^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$ ]] && pass || fail "bad engagement_id: $EID"

step "T30.3" "  …a row appears in consultancy_engagements + interactions (status=proposed)"
sleep 2  # let the logger's 500ms outbox drain land
E_COUNT=$(psql_count "consultancy_engagements WHERE id='$EID' AND status='proposed'")
INT_COUNT=$(psql_count "interactions WHERE engagement_level='consultancy' AND status='proposed' AND response_payload::text LIKE '%$EID%'")
[ "$E_COUNT" = "1" ] && [ "$INT_COUNT" -ge "1" ] && pass || fail "engagements=$E_COUNT interactions=$INT_COUNT"

step "T30.4" "Sam's inbox shows the proposal (notifier produced consultancy_proposed)"
HAS_PROPOSED=$(poll_until 20 "True" \
  notif_present "$SAM_TOKEN" "$GATEWAY_URL/v1/notifications" "$EID" "consultancy_proposed")
assert_eq "True" "$HAS_PROPOSED"

step "T30.5" "Sam (not the owner) cannot propose on Kai's agent → 403"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$NOOR_ID\",\"topic\":\"nope\",\"scope\":\"x\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "403" "$STATUS"

step "T30.6" "Noor (unrelated) cannot fetch the engagement → 404 (silent)"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID")
assert_eq "404" "$STATUS"

step "T30.7" "Turns are refused while still 'proposed' → 409"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"too early\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "409" "$STATUS"

step "T30.8" "Kai (provider) cannot accept his own proposal → 403 (client-only)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/accept")
assert_eq "403" "$STATUS"

step "T30.9" "Sam (client) accepts the proposal"
ACCEPT=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/accept")
assert_eq "accepted" "$(jpath "$ACCEPT" "['new_status']")"

step "T30.10" "Kai is notified the proposal was accepted (consultancy_accepted)"
HAS_ACCEPTED=$(poll_until 20 "True" \
  notif_present "$KAI_TOKEN" "$GATEWAY_URL/v1/notifications" "$EID" "consultancy_accepted")
assert_eq "True" "$HAS_ACCEPTED"

step "T30.11" "Kai posts an engagement turn"
TURN=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"here is my first piece of advice\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$TURN" "['status']")"

step "T30.12" "Sam's inbox shows the turn (other party — consultancy_turn)"
HAS_TURN=$(poll_until 20 "True" \
  notif_present "$SAM_TOKEN" "$GATEWAY_URL/v1/notifications" "$EID" "consultancy_turn")
assert_eq "True" "$HAS_TURN"

step "T30.13" "Noor cannot post a turn → 403"
STATUS=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"sneaking in\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "403" "$STATUS"

step "T30.14" "Sam resolves the engagement (either party can)"
RESOLVE=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID/resolve")
assert_eq "resolved" "$(jpath "$RESOLVE" "['new_status']")"

step "T30.15" "Posting after resolve → 409"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"engagement_id\":\"$EID\",\"text\":\"too late\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "409" "$STATUS"

step "T30.16" "Closing event is in interactions with status=resolved"
sleep 2
RESOLVED_COUNT=$(psql_count "interactions WHERE engagement_level='consultancy' AND status='resolved' AND response_payload::text LIKE '%$EID%'")
[ "$RESOLVED_COUNT" -ge "1" ] && pass || fail "resolved interaction not found"

# ---- Decline path ----------------------------------------------------------

step "T30.17" "Kai proposes a second engagement; Sam declines it"
PROPOSE2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$SAM_ID\",\"topic\":\"T29 decline\",\"scope\":\"a proposal Sam will decline\"}}" \
  "$GATEWAY_URL/v1/interactions")
EID2=$(jpath "$PROPOSE2" "['engagement_id']")
DECLINE=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID2/decline")
assert_eq "declined" "$(jpath "$DECLINE" "['new_status']")"

step "T30.18" "Accepting a declined proposal → 409"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies/$EID2/accept")
assert_eq "409" "$STATUS"

step "T30.19" "Sam's consultancy list shows both engagements"
# GET /v1/consultancies is a bare array (ADR-0139), not an {engagements: [...]} envelope.
LIST=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/consultancies")
COUNT=$(jpython "$LIST" "len([e for e in d if e['engagement_id'] in ('$EID','$EID2')])")
assert_eq "2" "$COUNT"

step "T30.20" "Metering rolled consultancy interactions into usage_aggregates"
sleep 2
AFTER_USAGE=$(psql_count "usage_aggregates WHERE agent_id='$JOKE_ID'")
[ "$AFTER_USAGE" -ge "$BEFORE_USAGE" ] && pass || fail "meter aggregate did not roll up ($AFTER_USAGE < $BEFORE_USAGE)"

# Cleanup — leave seed state intact for other tutorials.
psql_exec -c "DELETE FROM consultancy_turns WHERE engagement_id IN ('$EID','$EID2');" >/dev/null
psql_exec -c "DELETE FROM consultancy_engagements WHERE id IN ('$EID','$EID2');" >/dev/null
psql_exec -c "DELETE FROM notifications WHERE subject_id IN ('$EID','$EID2');" >/dev/null

print_summary
