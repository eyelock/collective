#!/usr/bin/env bash
# 38 — Agent withdrawal (Phase 4 Track C, FR74, ADR-0055).
#
# A Partner withdraws one of their agents: the agent is removed from active
# service, all its interactions are marked historical, the marketplace bundle
# disappears, partners who previously interacted with it are notified, and
# the gateway rejects new interactions on the withdrawn agent.
#
# Uses Kai's tell-me-a-joke agent (seeded, open access).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 38 — Agent withdrawal (FR74) ======================="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)

# ADR-0095: the fixed-UUID joke row is a collective TEMPLATE now — owner
# semantics (override, inbox routing, approval, withdrawal) live on KAI'S
# OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"
COLLECTIVE="c0"

# Ensure the joke agent has open access so Sam can interact before withdrawal.
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" > /dev/null

step "T38.1" "Sam interacts with the joke agent before withdrawal"
INTERACT=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"question\":\"tell me a joke\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$INTERACT" "['status']")"
sleep 2  # wait for logger to drain the interaction so caller collection sees Sam

step "T38.2" "Kai withdraws the joke agent"
WITHDRAW=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/withdraw?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "ok" "$(jpath "$WITHDRAW" "['status']")"
assert_nonempty "$(jpath "$WITHDRAW" "['withdrawn_at']")"

step "T38.3" "  …agents.withdrawn_at is now set in the database"
WITHDRAWN_SET=$(psql_count "agents WHERE id='$JOKE_ID' AND withdrawn_at IS NOT NULL")
assert_eq "1" "$WITHDRAWN_SET"

step "T38.4" "  …all interactions for the agent are marked is_historical"
sleep 1
HIST_COUNT=$(psql_count "interactions WHERE agent_id='$JOKE_ID' AND is_historical = true")
[ "$HIST_COUNT" -ge 1 ] && pass || fail "expected at least 1 historical interaction, got $HIST_COUNT"

step "T38.5" "  …the agent no longer appears in the collective's active agent list"
LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")
FOUND=$(jpython "$LIST" "any(a.get('agent_id')=='$JOKE_ID' for a in d)")
assert_eq "False" "$FOUND"

step "T38.6" "  …the marketplace bundle returns 404 for the withdrawn agent"
BUNDLE_STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/bundle?collective_id=$COLLECTIVE")
assert_eq "404" "$BUNDLE_STATUS"

step "T38.7" "  …the gateway rejects a new interaction on the withdrawn agent"
BLOCKED=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"question\":\"are you still there?\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "denied" "$(jpath "$BLOCKED" "['status']")"

step "T38.8" "  …Sam (affected caller) receives an agent_withdrawn notification"
sleep 2
NOTIF_COUNT=$(psql_count "notifications WHERE recipient_kind='partner' AND recipient_id='$SAM_ID' AND notification_type='agent_withdrawn' AND subject_id='$JOKE_ID'::uuid")
assert_eq "1" "$NOTIF_COUNT"

step "T38.9" "  …the workspace list still shows the agent to the owner (with withdrawn_at)"
WS_LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/kai/agents?collective_id=$COLLECTIVE&caller=$KAI_ID")
WITHDRAWN_AT=$(jpython "$WS_LIST" "next((a.get('withdrawn_at','') for a in d.get('agents',[]) if a.get('agent_id')=='$JOKE_ID'), '')")
[ -n "$WITHDRAWN_AT" ] && pass || fail "expected withdrawn_at to be populated in workspace list"

step "T38.10" "  …a second withdrawal attempt returns conflict (idempotent guard)"
SECOND=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/withdraw?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "409" "$SECOND"

step "T38.11" "  …a non-owner withdrawal attempt is rejected"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/withdraw?collective_id=$COLLECTIVE&caller=$SAM_ID")
[ "$DENIED" = "403" ] && pass || fail "expected 403, got $DENIED"

# Cleanup — restore the joke agent for other tutorials.
psql_exec -c "DELETE FROM notifications WHERE notification_type='agent_withdrawn' AND subject_id='$JOKE_ID'::uuid;" >/dev/null
psql_exec -c "UPDATE interactions SET is_historical = false WHERE agent_id='$JOKE_ID';" >/dev/null
psql_exec -c "UPDATE agents SET withdrawn_at = NULL WHERE id='$JOKE_ID';" >/dev/null
# Re-publish so T16/other tutorials can use the bundle.
curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/agents/$JOKE_ID/publish?collective_id=$COLLECTIVE&caller=$KAI_ID" >/dev/null

print_summary
