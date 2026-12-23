#!/usr/bin/env bash
# 50 — Collective-owned agents (ADR-0094, extended by ADR-0134).
#
# The platform fixtures (concierge, agent-builder, onboarding-guide) belong to
# the COLLECTIVE, not any partner: owner_scope='collective', NULL owner_partner.
# Since ADR-0134 they live in the collective's own workspace (slug
# '__collective__', owner_scope='collective') rather than carrying a NULL
# workspace_id. They therefore:
#
#   1. Appear in /v1/agents with owner_scope='collective' and no owner — the
#      LEFT JOIN must not drop them (the ADR's named sharp edge).
#   2. Vanish from a PARTNER's own workspace agent list (their home is the
#      collective workspace, not any partner's).
#   3. Are managed by a collective admin only — agent:manage_collective gates
#      edit/withdraw; a plain partner is refused (web shows the hint; registry
#      enforces).
#   4. Bill the CALLER — an interaction stamps the calling partner as
#      owner_partner on the interactions row (cost follows the caller).
#   5. Are approval-exempt — even with requires_approval set, the FR31 gate
#      does not park them (no owner to step in).
#
# TODO(ADR-0134): add collective-workspace SKILL coverage here once the stack is
# available in CI — (a) a collective admin (Kai) creates a skill in the
# collective workspace and attaches it to the concierge; (b) a member (Noor)
# invokes the concierge and the skill body is composed into the bundle; (c) a
# non-admin is refused skill create/attach in the collective workspace
# (agent:manage_collective gate); (d) provision-collective for a fresh collective
# creates '__collective__' and re-keys c0's collective skills into it. The
# permission branch is unit-tested (collective_workspace_skill_test.go) and the
# re-key round-trip has a live-DB check (provision-partner
# zz_skillcopy_integration_test.go, SKILLCOPY_IT=1); this chapter is the missing
# full-stack walk.
#
# Kai is a collective admin (seed); Noor is a plain partner.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 50 — Collective-owned agents (ADR-0094)  ============="

KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)

KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
COLLECTIVE="c0"
CONCIERGE="10000000-0000-0000-0000-000000000004"  # collective-owned fixture

step "T50.1" "Concierge appears in /v1/agents as owner_scope=collective with no owner"
LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")
SCOPE=$(jpython "$LIST" "next((a.get('owner_scope') for a in d if a.get('agent_id')=='$CONCIERGE'), 'MISSING')")
assert_eq "collective" "$SCOPE"

step "T50.2" "  …its owner_username is empty (the LEFT JOIN kept it, no owner attached)"
OWNER=$(jpython "$LIST" "next((a.get('owner_username','') for a in d if a.get('agent_id')=='$CONCIERGE'), 'MISSING')")
assert_eq "" "$OWNER"

step "T50.3" "Concierge does NOT appear in Kai's own workspace agent list"
WS=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/workspaces/kai/agents?collective_id=$COLLECTIVE&caller=$KAI_ID")
IN_WS=$(jpython "$WS" "any(a.get('agent_id')=='$CONCIERGE' for a in d.get('agents',[]))")
assert_eq "False" "$IN_WS"

step "T50.4" "A collective admin (Kai) may edit the collective agent (agent:manage_collective)"
EDIT=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"requires_approval":false}' \
  "$REGISTRY_URL/v1/agents/$CONCIERGE?collective_id=$COLLECTIVE&caller=$KAI_ID")
assert_eq "200" "$EDIT"

step "T50.5" "A plain partner (Noor) is refused — workspace agent:edit does not apply"
DENIED=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d '{"requires_approval":true}' \
  "$REGISTRY_URL/v1/agents/$CONCIERGE?collective_id=$COLLECTIVE&caller=$NOOR_ID")
assert_eq "403" "$DENIED"

step "T50.6" "An interaction with the collective agent bills the CALLER (Noor)"
INTERACT=$(curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$CONCIERGE\",\"engagement_level\":\"assistant\",\"payload\":{\"question\":\"what can I do here?\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$INTERACT" "['status']")"

step "T50.7" "  …the interactions row stamps Noor as owner_partner (cost follows the caller)"
# The logger drains the outbox → interactions; poll for Noor's stamp.
STAMPED=$(poll_until 10 "1" bash -c \
  "docker exec collective-postgres psql -U collective -d collective -tA -c \"SELECT count(*) FROM interactions WHERE agent_id='$CONCIERGE' AND caller_partner='$NOOR_ID' AND owner_partner='$NOOR_ID'\" 2>/dev/null | tr -d '[:space:]'" 2>/dev/null) \
  || STAMPED=$(docker exec collective-postgres psql -U collective -d collective -tA -c \
       "SELECT count(*) FROM interactions WHERE agent_id='$CONCIERGE' AND caller_partner='$NOOR_ID' AND owner_partner='$NOOR_ID'" 2>/dev/null | tr -d '[:space:]')
[ "${STAMPED:-0}" -ge 1 ] && pass || fail "expected the interaction stamped with Noor as owner_partner, got '$STAMPED'"

step "T50.8" "Approval exemption — even with requires_approval, the collective agent is not parked"
# Force the gate on, then prove the interaction runs synchronously (200 ok, not
# 202 pending_approval). Restore afterwards.
docker exec collective-postgres psql -U collective -d collective -c \
  "UPDATE agents SET requires_approval=true WHERE id='$CONCIERGE';" >/dev/null 2>&1
GATED=$(curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$CONCIERGE\",\"engagement_level\":\"assistant\",\"payload\":{\"question\":\"still open?\"}}" \
  "$GATEWAY_URL/v1/interactions")
GATED_STATUS=$(jpath "$GATED" "['status']")
docker exec collective-postgres psql -U collective -d collective -c \
  "UPDATE agents SET requires_approval=false WHERE id='$CONCIERGE';" >/dev/null 2>&1
[ "$GATED_STATUS" != "pending_approval" ] && pass || fail "collective agent was parked for approval (got status=$GATED_STATUS)"

# ---------------------------------------------------------------------------
# #502 gap 3 — end-to-end reachability guard for the decideAccess "collective"
# rung specifically. T50.6 above proves a collective-owned agent is reachable,
# but the concierge fixture is ACL'd "open · full" — it never exercises the
# "collective · every member → full" branch that c16db79 fixed (decideAccess
# had no case for it, so every member got 403 "no policy match"). The
# collective-starter agents (pick-me-some-music, say-it-better, ...) ARE
# ACL'd "collective · full", so invoking one as a non-owner member is the
# behavioural regression guard for that exact bug class: break the collective
# rung in decideAccess locally and this step is what turns red.

# The starter agents are seeded by provision-partner, not migrations — make
# sure they exist before asserting against them (fresh CI DB). Idempotent.
ensure_starter_fixtures

step "T50.9" "Resolve pick-me-some-music's id (collective-starter fixture, ACL'd collective:full)"
STARTER_LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE&q=pick-me-some-music")
PICK_ID=$(jpython "$STARTER_LIST" "next((a.get('agent_id') for a in d if a.get('name')=='pick-me-some-music'), '')")
assert_nonempty "$PICK_ID"

step "T50.10" "An ordinary member (Noor, not the owner — it has none) invokes it via /v1/interactions → 200"
PICK_RESULT=$(curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$PICK_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"question\":\"something for a late night drive\"}}" \
  "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$PICK_RESULT" "['status']")"

step "T50.11" "  …the response carries a non-empty response_field (a real answer, not a stub)"
TUNE=$(jpath "$PICK_RESULT" "['result']['tune']")
assert_nonempty "$TUNE"

step "T50.12" "  …the assistant-level safeguards wrapper is present (FR35/36/37)"
HAS_SAFEGUARDS=$(jpython "$PICK_RESULT" "d.get('safeguards') is not None")
assert_eq "True" "$HAS_SAFEGUARDS"

print_summary
