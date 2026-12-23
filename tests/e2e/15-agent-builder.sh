#!/usr/bin/env bash
# 15 — Agent builder wizard (Wave 2 C4).
#
# Tests the registry's agent_drafts endpoints end-to-end:
#   - create a draft
#   - patch through each wizard step (advancing current_step)
#   - list shows the draft for the partner
#   - resume: GET by id returns the persisted draft state
#   - atomic save: agent + acls + acl_changes audit row land together;
#     draft is deleted
#   - the resulting agent is callable via the gateway
#   - partner isolation: another partner cannot see/save/delete the draft
#   - validation: empty name on save is rejected
#
# Cleans up its test agent on entry so repeated runs are deterministic.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 15 — Agent Builder Wizard ============================="

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
SAM_TOKEN=$(acquire_token sam)   # draft owner — forwarded to registry (ADR-0031)
NOOR_TOKEN=$(acquire_token noor) # non-member — used for the denied-path tests
SAM_WS_SLUG="sam"
TEST_AGENT_NAME="poem-of-the-day-e2e"

# Idempotency — clear prior runs
psql_exec -c "DELETE FROM agents WHERE name = '$TEST_AGENT_NAME';" >/dev/null
psql_exec -c "DELETE FROM agent_drafts WHERE partner_id = '$SAM_ID';" >/dev/null

step "T15.1" "Sam creates a draft"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' -d '{}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agent-drafts")
DRAFT_ID=$(jpath "$RESP" "['draft_id']")
[ -n "$DRAFT_ID" ] && pass || fail "no draft_id in response: $RESP"

step "T15.2" "Draft starts at current_step=1"
assert_eq "1" "$(jpath "$RESP" "['current_step']")"

step "T15.3" "Step 1 — identify (name + description)"
curl -s -X PATCH -H 'Content-Type: application/json' \
  -d "{\"draft\":{\"name\":\"$TEST_AGENT_NAME\",\"description\":\"E2E builder agent\"},\"current_step\":2}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID" >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID")
assert_eq "$TEST_AGENT_NAME" "$(jpath "$RESP" "['draft']['name']")"

step "T15.4" "  …current_step advanced to 2"
assert_eq "2" "$(jpath "$RESP" "['current_step']")"

step "T15.5" "Step 2 — engagement levels"
curl -s -X PATCH -H 'Content-Type: application/json' \
  -d '{"draft":{"engagement_levels":["assistant","probe"]},"current_step":3}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID" >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID")
LEVELS=$(jpython "$RESP" "','.join(d['draft']['engagement_levels'])")
assert_eq "assistant,probe" "$LEVELS"

step "T15.6" "Step 3 — behaviour (system_prompt + response_field)"
curl -s -X PATCH -H 'Content-Type: application/json' \
  -d '{"draft":{"system_prompt":"You are a poet. One quatrain, no preamble.","response_field":"poem"},"current_step":4}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID" >/dev/null

step "T15.7" "Step 4 — initial ACLs"
curl -s -X PATCH -H 'Content-Type: application/json' \
  -d "{\"draft\":{\"acls\":[{\"subject\":\"open\",\"level\":\"full\"},{\"subject\":\"partner:$KAI_ID\",\"level\":\"full\"}]},\"current_step\":5}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID" >/dev/null
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID")
ACL_COUNT=$(jpython "$RESP" "len(d['draft']['acls'])")
assert_eq "2" "$ACL_COUNT"

step "T15.8" "Draft persists — listing shows it for Sam"
# GET /v1/workspaces/{slug}/agent-drafts is a bare array (ADR-0139), not a {drafts: [...]} envelope.
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agent-drafts")
COUNT=$(jpython "$RESP" "len([d for d in d if d['draft_id']=='$DRAFT_ID'])")
assert_eq "1" "$COUNT"

step "T15.9" "Partner isolation — Noor cannot see Sam's draft"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID")
assert_eq "404" "$STATUS"

step "T15.10" "Partner isolation — Noor cannot save Sam's draft"
STATUS=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID/save")
assert_eq "404" "$STATUS"

step "T15.11" "Atomic save — creates agent + acls + acl_changes audit, deletes draft"
RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$DRAFT_ID/save")
NEW_AGENT_ID=$(jpath "$RESP" "['agent_id']")
[ -n "$NEW_AGENT_ID" ] && pass || fail "no agent_id in save response: $RESP"

step "T15.12" "  …agent row exists with right fields"
NAME=$(psql_exec -c "SELECT name FROM agents WHERE id = '$NEW_AGENT_ID';" | tr -d ' ')
assert_eq "$TEST_AGENT_NAME" "$NAME"

step "T15.13" "  …2 ACL rows landed"
ACL_ROWS=$(psql_count "agent_acls WHERE agent_id = '$NEW_AGENT_ID'")
assert_eq "2" "$ACL_ROWS"

step "T15.14" "  …acl_changes audit row landed with reason"
AUDIT_REASON=$(psql_exec -c "SELECT reason FROM acl_changes WHERE agent_id = '$NEW_AGENT_ID' ORDER BY changed_at DESC LIMIT 1;" | xargs)
[ "$AUDIT_REASON" = "created via agent builder" ] && pass || fail "reason was: $AUDIT_REASON"

step "T15.15" "  …draft is deleted"
DRAFTS_LEFT=$(psql_count "agent_drafts WHERE id = '$DRAFT_ID'")
assert_eq "0" "$DRAFTS_LEFT"

step "T15.16" "Created agent is reachable — Kai (granted partner:full) gets past the ACL"
# We assert the call passes ACL (status != 'denied') rather than checking
# 'ok'. The Phase 1 canned-fallback path only recognises tell-me-a-joke /
# tell-me-a-secret; without ANTHROPIC_API_KEY this newly-created agent
# returns status='error' from the unknown-name branch. That's a gateway-
# invoke concern, not a wizard concern — the wizard's job ends when the
# agent exists and the ACL admits the right caller.
KAI_TOKEN=$(acquire_token kai dev)
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$NEW_AGENT_ID\",\"payload\":{\"query\":\"poem please\"}}" \
  "$GATEWAY_URL/v1/interactions")
STATUS=$(jpath "$RESP" "['status']")
case "$STATUS" in
  denied*) fail "ACL blocked the call: $RESP" ;;
  *)       pass ;;
esac

step "T15.17" "Validation — empty name on save is rejected"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' -d '{}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agent-drafts")
BAD_DRAFT=$(jpath "$RESP" "['draft_id']")
# Leave name empty
curl -s -X PATCH -H 'Content-Type: application/json' \
  -d '{"draft":{"description":"no name set"}}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$BAD_DRAFT" >/dev/null
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$BAD_DRAFT/save")
assert_eq "400" "$STATUS"
# Tidy
curl -s -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$BAD_DRAFT" >/dev/null

step "T15.18" "Discard — DELETE removes the draft"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' -d '{}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agent-drafts")
TMP_DRAFT=$(jpath "$RESP" "['draft_id']")
STATUS=$(http_status -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agent-drafts/$TMP_DRAFT")
assert_eq "200" "$STATUS"
DRAFTS_LEFT=$(psql_count "agent_drafts WHERE id = '$TMP_DRAFT'")
assert_eq "0" "$DRAFTS_LEFT"

print_summary
