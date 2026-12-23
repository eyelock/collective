#!/usr/bin/env bash
# 42 — Profile visibility + public collective showcase (FR69, FR71, ADR-0068).
#
# FR69: a Partner controls who can see their profile (public / collective /
#       private). Private profiles are hidden from other members in /v1/members
#       but remain visible to the owner.
# FR71: the collective exposes an unauthenticated capability showcase at
#       /v1/public/collective — collective name + the OPEN agents of partners
#       whose profile_visibility = 'public'. Toggling a partner's visibility, or
#       an agent's open ACL, changes what the world sees.
#
# Self-contained: creates its own agent so it does not depend on the seed
# agents' state (e.g. tutorial 38 terminally withdraws tell-me-a-joke).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 42 — Profile visibility + public showcase (FR69/FR71) ==="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)
COLLECTIVE="c0"
KAI_WS="kai"
AGENT_NAME="public-probe-e2e"

set_visibility() {  # $1=token $2=username $3=visibility
  curl -s -X PATCH -H 'Content-Type: application/json' \
    -d "{\"profile_visibility\":\"$3\"}" \
    -H "Authorization: Bearer $1" \
    "$REGISTRY_URL/v1/partners/$2?collective_id=$COLLECTIVE"
}
public_agent_present() {  # echoes True/False — is AGENT_NAME on the public page?
  local pub
  pub=$(curl -s "$REGISTRY_URL/v1/public/collective?collective_id=$COLLECTIVE")
  jpython "$pub" "any(a.get('name')=='$AGENT_NAME' for a in d.get('agents',[]))"
}

step "T42.1" "The public showcase is reachable without authentication"
PUB=$(curl -s "$REGISTRY_URL/v1/public/collective?collective_id=$COLLECTIVE")
assert_eq "Collective Zero" "$(jpath "$PUB" "['name']")"

step "T42.2" "Kai creates an open agent and sets her profile to public"
AGENT=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"$AGENT_NAME\",\"description\":\"Visible on the public page\",\"classification\":\"assistant\",\"response_field\":\"review\"}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/$KAI_WS/agents")
AGENT_ID=$(jpath "$AGENT" "['agent_id']")
assert_nonempty "$AGENT_ID"

curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls" > /dev/null

step "T42.3" "  …PATCH /v1/partners/kai sets profile_visibility=public (self-edit)"
VIS=$(set_visibility "$KAI_TOKEN" kai public)
assert_eq "ok" "$(jpath "$VIS" "['status']")"

step "T42.4" "FR71: the open agent of a public partner appears on the showcase"
assert_eq "True" "$(public_agent_present)"

step "T42.5" "  …carrying its owner attribution (by kai)"
PUB=$(curl -s "$REGISTRY_URL/v1/public/collective?collective_id=$COLLECTIVE")
OWNER=$(jpython "$PUB" "next((a.get('owner_username') for a in d.get('agents',[]) if a.get('name')=='$AGENT_NAME'),'')")
assert_eq "kai" "$OWNER"

step "T42.6" "FR69: making the owner non-public removes their agents from the showcase"
set_visibility "$KAI_TOKEN" kai collective > /dev/null
assert_eq "False" "$(public_agent_present)"

step "T42.7" "FR71: only OPEN agents show — a public partner's non-open agent is excluded"
set_visibility "$KAI_TOKEN" kai public > /dev/null
curl -s -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"denied"}]}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls" > /dev/null
assert_eq "False" "$(public_agent_present)"

step "T42.8" "FR69: a private profile is hidden from other members in /v1/members"
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
set_visibility "$NOOR_TOKEN" noor private > /dev/null
MEMBERS=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE")
assert_eq "False" "$(jpython "$MEMBERS" "any(m.get('username')=='noor' for m in d)")"

step "T42.9" "  …but a private profile is still visible to its own owner"
MEMBERS=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE")
assert_eq "True" "$(jpython "$MEMBERS" "any(m.get('username')=='noor' for m in d)")"

# Cleanup — restore default visibility so later state is neutral, and drop the
# probe agent created by this test.
set_visibility "$KAI_TOKEN" kai collective > /dev/null
set_visibility "$NOOR_TOKEN" noor collective > /dev/null
psql_exec -c "DELETE FROM agent_acls WHERE agent_id='$AGENT_ID'::uuid;" >/dev/null
psql_exec -c "DELETE FROM agents WHERE id='$AGENT_ID'::uuid;" >/dev/null

print_summary
