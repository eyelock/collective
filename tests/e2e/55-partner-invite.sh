#!/usr/bin/env bash
# 55 — Collective-direct Partner invite (ADR-0120). The membership on-ramp's
# COLLECTIVE lane: a collective admin invites a full Partner directly — distinct
# from the personal Associate-from-card lane (chapter 32/43). What this proves:
#   - the endpoint is gated on collective:admin, NOT network:invite (403 for a
#     non-admin);
#   - the admin supplies the invitee EMAIL; the invitee sets their own username +
#     PASSWORD at activation, which creates a REAL Keycloak login (ADR-0120 — no
#     more dead-end member-session tokens);
#   - THE LOCKOUT FIX: the new Partner can log in via normal OIDC (password grant)
#     and the token carries collective_id (hardcoded realm mapper) — they can log
#     out and back in forever;
#   - partners.id == the Keycloak sub; acceptance provisions their OWN workspace +
#     workspace.owner + the template agent set (ADR-0095);
#   - NO network_membership edge (a Partner is unattached) — keeps ADR-0099
#     coherent (standing-by-absence ⇒ 'partner');
#   - the new Partner can immediately publish an agent;
#   - the admin can list + revoke pending invites (a revoked token 409s).
#
# Requires the gateway to run with COLLECTIVE_PROVISIONER_SECRET (mprocs + CI).
# Self-contained: tears down the partner / workspace / agents / invitations / the
# Keycloak user it creates, so re-runs are clean.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 55 — Collective-direct Partner invite (ADR-0120) ======"

KAI_TOKEN=$(acquire_token kai)     # founding collective.admin (c0)
SAM_TOKEN=$(acquire_token sam)     # a Partner WITHOUT collective:admin
COLLECTIVE="c0"
KAI_ID="00000000-0000-0000-0000-000000000001"
NEW_USER="newpartner-e2e"
NEW_DISPLAY="New Partner (e2e-55)"
NEW_EMAIL="newpartner-e2e@example.com"
NEW_PASS="hunter2hunter-e2e"
ADMIN_INV="$REGISTRY_URL/v1/admin/invitations"

st() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

# Master-admin token, for deleting the Keycloak user in cleanup (dev only).
kc_admin_token() {
  curl -s -X POST "$KEYCLOAK_URL/realms/master/protocol/openid-connect/token" \
    -d "grant_type=password&client_id=admin-cli&username=${KEYCLOAK_ADMIN:-admin}&password=${KEYCLOAK_ADMIN_PASSWORD:-admin}" \
    | python3 -c "import json,sys; print(json.load(sys.stdin).get('access_token',''))"
}

# ---- deterministic re-run: tear down anything a prior run minted -------------
cleanup() {
  local pid wsid atok kcid
  pid=$(psql_exec -c "SELECT id FROM partners WHERE username='$NEW_USER';" | tr -d ' ')
  if [ -n "$pid" ]; then
    wsid=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='$NEW_USER';" | tr -d ' ')
    [ -n "$wsid" ] && psql_exec -c "DELETE FROM agents WHERE workspace_id='$wsid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM invitations WHERE accepted_partner_id='$pid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM network_membership WHERE member_partner_id='$pid' OR introducer_partner_id='$pid';" >/dev/null 2>&1
    [ -n "$wsid" ] && psql_exec -c "DELETE FROM workspaces WHERE id='$wsid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM partners WHERE id='$pid';" >/dev/null 2>&1
  fi
  psql_exec -c "DELETE FROM invitations WHERE tier='partner' AND inviter_partner_id='$KAI_ID' AND status <> 'accepted';" >/dev/null 2>&1
  # Remove the Keycloak login so the username/email is free on re-run.
  atok=$(kc_admin_token)
  if [ -n "$atok" ]; then
    kcid=$(curl -s "$KEYCLOAK_URL/admin/realms/$COLLECTIVE/users?username=$NEW_USER" -H "Authorization: Bearer $atok" | python3 -c "import json,sys; d=json.load(sys.stdin); print(d[0]['id'] if d else '')")
    [ -n "$kcid" ] && curl -s -o /dev/null -X DELETE "$KEYCLOAK_URL/admin/realms/$COLLECTIVE/users/$kcid" -H "Authorization: Bearer $atok"
  fi
}
cleanup

# ---- the gate: collective:admin, not network:invite -------------------------

step "T55.1" "A non-admin Partner (Sam) is refused — 403 (collective:admin gate, not network:invite)"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' -d "{\"email\":\"$NEW_EMAIL\"}" "$ADMIN_INV")"

step "T55.2" "The admin (Kai) strikes a card-less Partner invite with the invitee email → a one-time token"
INV=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' -d "{\"email\":\"$NEW_EMAIL\"}" "$ADMIN_INV")
RAW_TOKEN=$(jpath "$INV" "['token']")
INV_ID=$(jpath "$INV" "['invitation_id']")
assert_nonempty "$RAW_TOKEN"

step "T55.3" "  …creating without an email is refused — 400 (email is required, ADR-0120)"
assert_eq "400" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' -d '{}' "$ADMIN_INV")"

step "T55.4" "  …it lists for the admin as a pending tier='partner' invite"
# GET /v1/admin/invitations is a bare array (ADR-0139), not a {invitations: [...]} envelope.
LIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$ADMIN_INV")
assert_eq "True" "$(jpython "$LIST" "any(i['invitation_id']=='$INV_ID' and i['tier']=='partner' and i['status']=='pending' for i in d)")"

# ---- activation: self-named + password → a real Keycloak login --------------

step "T55.5" "Activating without a password is rejected — 400 (ADR-0120)"
assert_eq "400" "$(st -X POST -H 'Content-Type: application/json' -d "{\"token\":\"$RAW_TOKEN\",\"username\":\"$NEW_USER\"}" "$GATEWAY_URL/v1/invitations/accept")"

step "T55.6" "The invitee sets username + password and activates → 200, tier=partner, NO member token"
ACCEPT=$(curl -s --max-time 10 -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW_TOKEN\",\"username\":\"$NEW_USER\",\"display_name\":\"$NEW_DISPLAY\",\"password\":\"$NEW_PASS\"}" \
  "$GATEWAY_URL/v1/invitations/accept")
assert_eq "partner" "$(jpath "$ACCEPT" "['tier']")"

step "T55.7" "  …acceptance returns NO token (the invitee logs in via OIDC, not a member session)"
assert_eq "True" "$(jpython "$ACCEPT" "'token' not in d")"

step "T55.8" "THE LOCKOUT FIX — the new Partner logs in via Keycloak (password grant)"
USER_TOKEN=$(acquire_token "$NEW_USER" "$NEW_PASS")
assert_nonempty "$USER_TOKEN"

step "T55.9" "  …the login token carries collective_id (hardcoded realm mapper)"
assert_eq "$COLLECTIVE" "$(decode_jwt "$USER_TOKEN" | python3 -c "import json,sys;print(json.load(sys.stdin).get('collective_id',''))")"

step "T55.10" "  …partners.id == the Keycloak sub (so partner_id falls back to sub)"
SUB=$(decode_jwt "$USER_TOKEN" | python3 -c "import json,sys;print(json.load(sys.stdin)['sub'])")
assert_eq "$SUB" "$(psql_exec -c "SELECT id FROM partners WHERE username='$NEW_USER';" | tr -d ' ')"

step "T55.11" "  …the login token works against the registry (reads own profile)"
assert_eq "200" "$(st -H "Authorization: Bearer $USER_TOKEN" "$REGISTRY_URL/v1/partners/$NEW_USER/profile")"

step "T55.12" "  …the new Partner OWNS their own workspace (slug = username)"
WS=$(curl -s -H "Authorization: Bearer $USER_TOKEN" "$REGISTRY_URL/v1/workspaces/$NEW_USER")
assert_eq "$NEW_USER" "$(jpath "$WS" "['owner_username']")"

step "T55.13" "  …NO introducer edge exists — a Partner is unattached (keeps ADR-0099 coherent)"
assert_eq "0" "$(psql_count "network_membership nm JOIN partners p ON p.id=nm.member_partner_id WHERE p.username='$NEW_USER'")"

step "T55.14" "  …the template agent set was seeded into the new workspace (ADR-0095)"
assert_nonempty "$(agent_id_by_name "$USER_TOKEN" "$NEW_USER" tell-me-a-joke)"

step "T55.15" "  …and the new Partner can immediately publish an agent of their own"
PUB=$(curl -s -X POST -H "Authorization: Bearer $USER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"first-agent-e2e","description":"e2e","classification":"assistant","response_field":"review"}' \
  "$REGISTRY_URL/v1/workspaces/$NEW_USER/agents")
assert_nonempty "$(jpath "$PUB" "['agent_id']")"

# ---- list + revoke ----------------------------------------------------------

step "T55.16" "The admin strikes a second invite, then revokes it → 200"
INV2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' -d "{\"email\":\"second-e2e@example.com\"}" "$ADMIN_INV")
RAW2=$(jpath "$INV2" "['token']")
INV2_ID=$(jpath "$INV2" "['invitation_id']")
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$ADMIN_INV/$INV2_ID/revoke")"

step "T55.17" "  …a non-admin cannot revoke — 403 (the gate again)"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $SAM_TOKEN" "$ADMIN_INV/$INV2_ID/revoke")"

step "T55.18" "  …the revoked token can no longer be activated — 409"
assert_eq "409" "$(st -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW2\",\"username\":\"other-e2e-55\",\"password\":\"$NEW_PASS\"}" "$GATEWAY_URL/v1/invitations/accept")"

cleanup

print_summary
