#!/usr/bin/env bash
# 39 — Interaction approval gate (FR31, ADR-0054).
#
# An agent owner can intervene in an incoming interaction before the agent acts:
# mark the agent requires_approval, and a qualifying assistant interaction is
# parked (status pending_approval, HTTP 202) instead of run. The owner then
# approves (the gateway invokes the agent + records the real interaction) or
# stops it (terminal). Verifies the enable→park→approve happy path, the stop
# path, owner-only authorization, the pending queue, notifications, and that
# disabling the gate restores synchronous behaviour.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 39 — Interaction approval gate (FR31) ================="

SAM_ID="00000000-0000-0000-0000-000000000003"   # caller
KAI_ID="00000000-0000-0000-0000-000000000001"   # owner of the joke agent

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)

# ADR-0095: the fixed-UUID joke row is a collective TEMPLATE now — owner
# semantics (override, inbox routing, approval, withdrawal) live on KAI'S
# OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# The gate is a flag on a shared seed agent — always restore it, even if the
# script aborts midway, so later tutorials see the joke agent ungated.
restore_gate() {
  curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
    -d '{"requires_approval":false}' "$REGISTRY_URL/v1/agents/$JOKE_ID" >/dev/null 2>&1 || true
}
trap restore_gate EXIT

# Restore baseline ACL so Sam (and the owner) can reach the joke agent.
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

# ---- Enable the gate -------------------------------------------------------

step "T39.1" "Kai (owner) marks the joke agent requires_approval"
ENABLE=$(curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"requires_approval":true}' "$REGISTRY_URL/v1/agents/$JOKE_ID")
assert_eq "True" "$(jpath "$ENABLE" "['requires_approval']")"

# ---- Park: caller interacts → pending --------------------------------------

step "T39.2" "Sam interacts → parked (202, status pending_approval)"
# Capture body + HTTP code from one call (the gate must not invoke the agent).
PARK_RAW=$(curl -s -w $'\n%{http_code}' -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"tell me one\"}}" \
  "$GATEWAY_URL/v1/interactions")
CODE=$(printf '%s' "$PARK_RAW" | tail -n1)
PARK=$(printf '%s' "$PARK_RAW" | sed '$d')
assert_eq "pending_approval" "$(jpath "$PARK" "['status']")"
PID=$(jpath "$PARK" "['interaction_id']")

step "T39.3" "  …the request returns 202 Accepted (the agent did not run)"
assert_eq "202" "$CODE"

step "T39.4" "  …a pending_interactions row + a pending_approval interaction land"
sleep 2  # logger's 500ms outbox drain
PEND_COUNT=$(psql_count "pending_interactions WHERE id='$PID' AND status='pending_approval'")
INT_COUNT=$(psql_count "interactions WHERE status='pending_approval' AND outbox_id='$PID'")
[ "$PEND_COUNT" = "1" ] && [ "$INT_COUNT" -ge "1" ] && pass || fail "pending=$PEND_COUNT interactions=$INT_COUNT"

step "T39.5" "Kai is notified the interaction is pending his approval"
HAS_PENDING=$(poll_until 20 "True" \
  notif_present "$KAI_TOKEN" "$GATEWAY_URL/v1/notifications" "$PID" "interaction_pending_approval")
assert_eq "True" "$HAS_PENDING"

# ---- Authorization: owner-only ---------------------------------------------

step "T39.6" "Sam (caller, not owner) cannot approve → 404 (silent)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/interactions/$PID/approve")
assert_eq "404" "$STATUS"

step "T39.7" "Noor (unrelated) cannot stop it → 404 (silent)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/interactions/$PID/stop")
assert_eq "404" "$STATUS"

step "T39.8" "Kai's pending queue lists the parked interaction"
QUEUE=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/interactions?status=pending_approval")
# GET /v1/interactions is a bare array (ADR-0139), not a {caller,pending: [...]} envelope.
IN_QUEUE=$(jpython "$QUEUE" "any(p['interaction_id']=='$PID' for p in d)")
assert_eq "True" "$IN_QUEUE"

# ---- Approve: owner runs the agent -----------------------------------------

step "T39.9" "Kai approves → the agent runs, status ok, result carries the joke"
APPROVE=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/interactions/$PID/approve")
assert_eq "ok" "$(jpath "$APPROVE" "['status']")"
RESULT_ID=$(jpath "$APPROVE" "['interaction_id']")

step "T39.10" "  …the real interaction is recorded (status=ok, carries pending_id)"
sleep 2
OK_COUNT=$(psql_count "interactions WHERE status='ok' AND outbox_id='$RESULT_ID' AND response_payload::text LIKE '%$PID%'")
[ "$OK_COUNT" -ge "1" ] && pass || fail "approved interaction not found"

step "T39.11" "  …the pending row is now status=approved"
APPROVED_COUNT=$(psql_count "pending_interactions WHERE id='$PID' AND status='approved'")
assert_eq "1" "$APPROVED_COUNT"

step "T39.12" "Sam is notified his interaction was approved"
HAS_APPROVED=$(poll_until 20 "True" \
  notif_present "$SAM_TOKEN" "$GATEWAY_URL/v1/notifications" "$PID" "interaction_approved")
assert_eq "True" "$HAS_APPROVED"

step "T39.13" "Approving again → 409 (no longer pending)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/interactions/$PID/approve")
assert_eq "409" "$STATUS"

# ---- Stop path -------------------------------------------------------------

step "T39.14" "Sam interacts again; Kai stops it (terminal)"
PARK2=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"and another\"}}" \
  "$GATEWAY_URL/v1/interactions")
PID2=$(jpath "$PARK2" "['interaction_id']")
STOP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/interactions/$PID2/stop")
assert_eq "stopped" "$(jpath "$STOP" "['status']")"

step "T39.15" "  …the pending row is now status=stopped"
STOPPED_COUNT=$(psql_count "pending_interactions WHERE id='$PID2' AND status='stopped'")
assert_eq "1" "$STOPPED_COUNT"

step "T39.16" "Sam is notified his interaction was stopped"
HAS_STOPPED=$(poll_until 20 "True" \
  notif_present "$SAM_TOKEN" "$GATEWAY_URL/v1/notifications" "$PID2" "interaction_stopped")
assert_eq "True" "$HAS_STOPPED"

# ---- Disable the gate restores synchronous behaviour -----------------------

step "T39.17" "Kai disables approval; Sam's interaction now runs synchronously"
curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"requires_approval":false}' "$REGISTRY_URL/v1/agents/$JOKE_ID" >/dev/null
DIRECT=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"now\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$DIRECT" "['status']")"

# Cleanup — remove the parked rows + their notifications; the trap ungates the
# agent. Leave seed state intact for other tutorials.
psql_exec -c "DELETE FROM pending_interactions WHERE owner_partner='$KAI_ID' AND caller_partner='$SAM_ID';" >/dev/null
psql_exec -c "DELETE FROM notifications WHERE subject_id IN ('$PID','$PID2');" >/dev/null

print_summary
