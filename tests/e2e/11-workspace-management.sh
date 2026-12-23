#!/usr/bin/env bash
# 11 — Workspace management (Wave 1 C1).
#
# Walks through the workspace HTTP API end-to-end:
#   - list visible workspaces
#   - inspect workspace detail
#   - create a new agent in the workspace
#   - new agent's ACL set is empty (fail-closed)
#   - grant a partner full access; verify they can call the agent
#   - revoke that partner; their next call is 403 with no service restart
#   - add a co-admin; verify they can edit ACLs but not transfer
#
# Additive-only: leaves the new agent + co-admin assignment behind.
# Re-running on the same DB just no-ops where state is already present.
# Destructive flows (transfer, delete) live in the tutorial markdown.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 11 — Workspace Management ============================="

SAM_ID="00000000-0000-0000-0000-000000000003"
KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
SAM_TOKEN=$(acquire_token sam)   # workspace owner — forwarded to registry (ADR-0031)
NOOR_TOKEN=$(acquire_token noor) # non-member — used for the denied-path tests
SAM_WS_SLUG="sam"
TEST_AGENT_NAME="review-my-css-e2e"

# Make commands idempotent across re-runs:
#   - delete any prior test agent (cascades to its ACLs)
#   - drop any prior co_admin role assignment for noor on sam's workspace
psql_exec -c "DELETE FROM agents WHERE name = '$TEST_AGENT_NAME';" >/dev/null
psql_exec -c "DELETE FROM role_assignments WHERE scope_type = 'workspace'
              AND scope_id = (SELECT id FROM workspaces WHERE slug = '$SAM_WS_SLUG')
              AND partner_id = '$NOOR_ID';" >/dev/null

step "T11.1" "Sam lists workspaces — sees his own"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces")
COUNT=$(jpython "$RESP" "len([w for w in d['workspaces'] if w['slug']=='sam'])")
assert_eq "1" "$COUNT"

step "T11.2" "Workspace detail shows Sam as owner"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG")
assert_eq "sam" "$(jpath "$RESP" "['owner_username']")"

step "T11.3" "Sam creates a new agent in his workspace"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"$TEST_AGENT_NAME\",\"description\":\"E2E test agent\",\"classification\":\"assistant\",\"response_field\":\"review\"}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agents")
NEW_AGENT_ID=$(jpath "$RESP" "['agent_id']")
[ -n "$NEW_AGENT_ID" ] && [ "$NEW_AGENT_ID" != "None" ] && pass || fail "no agent_id returned: $RESP"

step "T11.4" "New agent's ACL set starts empty (fail-closed)"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$NEW_AGENT_ID/acls")
ACL_COUNT=$(jpython "$RESP" "len(d['acls'])")
assert_eq "0" "$ACL_COUNT"

step "T11.5" "Kai cannot call the new agent (no ACL row → default deny)"
KAI_TOKEN=$(acquire_token kai)
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$NEW_AGENT_ID\"}" "$GATEWAY_URL/v1/interactions")
assert_eq "403" "$STATUS"

step "T11.6" "Sam grants Kai full access via partner: ACL"
RESP=$(curl -s -X PUT -H 'Content-Type: application/json' \
  -d "{\"acls\":[{\"subject\":\"partner:$KAI_ID\",\"level\":\"full\"}],\"reason\":\"T11 grant\"}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$NEW_AGENT_ID/acls")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T11.7" "Kai can now call the agent (200)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$NEW_AGENT_ID\"}" "$GATEWAY_URL/v1/interactions")
assert_eq "200" "$STATUS"

step "T11.8" "Sam revokes Kai (ACL set back to empty)"
RESP=$(curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[],"reason":"T11 revoke"}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$NEW_AGENT_ID/acls")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T11.9" "Kai's next call returns 403 — no service restart needed"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$NEW_AGENT_ID\"}" "$GATEWAY_URL/v1/interactions")
assert_eq "403" "$STATUS"

step "T11.10" "Sam grants Noor co_admin role on his workspace"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"username":"noor","role_slug":"workspace.co_admin"}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/members")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T11.11" "Noor (co_admin) can edit the agent's ACLs"
RESP=$(curl -s -X PUT -H 'Content-Type: application/json' \
  -d "{\"acls\":[{\"subject\":\"partner:$NOOR_ID\",\"level\":\"full\"}]}" \
  -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$NEW_AGENT_ID/acls")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T11.12" "Noor (co_admin) cannot transfer Sam's workspace (403)"
STATUS=$(http_status -X POST -H 'Content-Type: application/json' \
  -d '{"new_owner_username":"kai"}' \
  -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/transfer")
assert_eq "403" "$STATUS"

step "T11.13" "Members list shows Sam as owner + Noor as co_admin"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/members")
HAS_BOTH=$(jpython "$RESP" "({m['username']: m['role_slug'] for m in d['members']}.get('sam')=='workspace.owner') and ({m['username']: m['role_slug'] for m in d['members']}.get('noor')=='workspace.co_admin')")
assert_eq "True" "$HAS_BOTH"

# Cleanup so other tests see the world in its seeded shape.
curl -s -X DELETE -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$NEW_AGENT_ID" >/dev/null
psql_exec -c "DELETE FROM role_assignments WHERE scope_type = 'workspace'
              AND scope_id = (SELECT id FROM workspaces WHERE slug = '$SAM_WS_SLUG')
              AND partner_id = '$NOOR_ID';" >/dev/null

print_summary
