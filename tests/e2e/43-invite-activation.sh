#!/usr/bin/env bash
# 43 — Lighter invites + invitee self-named activation (FR72, ADR-0069).
#
# This chapter owns the ACTIVATION mechanics, not the membership model (that is
# tutorial 32, ADR-0077). Under ADR-0077 an invite is struck FROM a contractor
# card — there is no bare contractor-tier invite anymore — so the setup creates a
# card first, then strikes the invite. What 43 proves stays the same:
#   - a Partner issues a LIGHTER invite — NO username chosen at invite time;
#   - the invitee supplies their own username + display name when they activate
#     (anonymously, the token is the credential), on the public-page path;
#   - the token is single-use (409 on reuse) and a taken username collides (409).
#
# Self-contained: invites into Kai's workspace, uses a fresh card + username, and
# tears down the card / edge / member / invitations it created so re-runs are clean.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 43 — Invite activation (FR72 reshape, ADR-0069) ======="

KAI_TOKEN=$(acquire_token kai)
COLLECTIVE="c0"
KAI_WS="kai"
KAI_ID="00000000-0000-0000-0000-000000000001"   # Kai owns the 'kai' workspace
NEW_USER="freshknight-e2e"
CARD_NAME="Fresh Knight (e2e-43)"

st() { curl -s -o /dev/null -w '%{http_code}' "$@"; }

# ---- pre-clean residue from a prior run (deterministic re-run) --------------
cleanup() {
  local aid
  aid=$(psql_exec -c "SELECT id FROM partners WHERE username='$NEW_USER';" | tr -d ' ')
  if [ -n "$aid" ]; then
    psql_exec -c "DELETE FROM network_membership WHERE member_partner_id='$aid';" >/dev/null 2>&1
    # ADR-0077 mints a network edge (and may link a converted card) for the
    # activated partner — both block the FK delete and used to leave residue
    # partners behind (the 'freshknight-e2e' rows in dev DBs).
    psql_exec -c "UPDATE contractor_cards SET member_partner_id=NULL WHERE member_partner_id='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM network_membership WHERE member_partner_id='$aid' OR introducer_partner_id='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM partners WHERE id='$aid';" >/dev/null 2>&1
  fi
  psql_exec -c "DELETE FROM invitations WHERE card_id IN (SELECT id FROM contractor_cards WHERE owner_partner_id='$KAI_ID' AND name='$CARD_NAME');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM contractor_cards WHERE owner_partner_id='$KAI_ID' AND name='$CARD_NAME';" >/dev/null 2>&1
  kc_delete_user "$COLLECTIVE" "$NEW_USER"   # ADR-0121: free the Keycloak login on re-run
}
cleanup

# A lighter invite is struck FROM a contractor card (ADR-0077) — so make one.
# The card needs a contact email: activation creates a real Keycloak login from
# it (ADR-0121). This is tutorial 32's territory; 43 only needs a token to activate.
NEW_PASS="freshknight-pw-e2e"
CARD_ID=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"$CARD_NAME\",\"contact\":\"$NEW_USER@e2e.example.com\",\"skills\":[\"e2e\"],\"availability\":\"available\"}" \
  "$REGISTRY_URL/v1/workspaces/$KAI_WS/cards")" "['card_id']")

step "T43.1" "Kai strikes a lighter invite from a card — no username at invite time"
INV=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"card_id\":\"$CARD_ID\"}" "$REGISTRY_URL/v1/workspaces/$KAI_WS/invitations")
RAW_TOKEN=$(jpath "$INV" "['token']")
assert_nonempty "$RAW_TOKEN"

step "T43.2" "Activating without a username is rejected — 400 (ADR-0069)"
assert_eq "400" "$(st -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW_TOKEN\",\"password\":\"$NEW_PASS\"}" "$GATEWAY_URL/v1/invitations/accept")"

step "T43.3" "Activating without a password is rejected — 400 (ADR-0121)"
assert_eq "400" "$(st -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW_TOKEN\",\"username\":\"$NEW_USER\"}" "$GATEWAY_URL/v1/invitations/accept")"

step "T43.4" "The invitee names themselves + sets a password → 200 (a real Keycloak login, ADR-0121)"
ACCEPT=$(curl -s --max-time 10 -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW_TOKEN\",\"username\":\"$NEW_USER\",\"display_name\":\"Fresh Knight\",\"password\":\"$NEW_PASS\"}" \
  "$GATEWAY_URL/v1/invitations/accept")
assert_eq "associate" "$(jpath "$ACCEPT" "['tier']")"

step "T43.5" "  …a partner row exists with the invitee-chosen username"
PARTNER_COUNT=$(psql_count "partners WHERE username='$NEW_USER' AND collective_id=(SELECT id FROM collectives WHERE slug='$COLLECTIVE')")
assert_eq "1" "$PARTNER_COUNT"

step "T43.6" "  …the invitee can LOG IN via Keycloak and the token reads their own profile"
MEMBER_TOKEN=$(acquire_token "$NEW_USER" "$NEW_PASS")
assert_eq "200" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$REGISTRY_URL/v1/partners/$NEW_USER/profile")"

step "T43.7" "  …the introducer edge points at the inviting Partner's workspace (Kai), as an associate"
EDGE_COUNT=$(psql_count "network_membership nm
  JOIN partners p ON p.id = nm.member_partner_id
  JOIN workspaces w ON w.id = nm.workspace_id
  WHERE p.username='$NEW_USER' AND w.slug='$KAI_WS' AND nm.tier='associate'")
assert_eq "1" "$EDGE_COUNT"

step "T43.8" "The token is single-use — reusing it (even with a new name) is rejected, 409"
assert_eq "409" "$(st -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW_TOKEN\",\"username\":\"other-e2e\",\"password\":\"$NEW_PASS\"}" "$GATEWAY_URL/v1/invitations/accept")"

step "T43.9" "A second invite + an already-taken username is rejected — 409"
CARD2_ID=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"$CARD_NAME\",\"contact\":\"$NEW_USER-2@e2e.example.com\",\"skills\":[\"e2e\"],\"availability\":\"available\"}" \
  "$REGISTRY_URL/v1/workspaces/$KAI_WS/cards")" "['card_id']")
INV2=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"card_id\":\"$CARD2_ID\"}" "$REGISTRY_URL/v1/workspaces/$KAI_WS/invitations")
RAW2=$(jpath "$INV2" "['token']")
assert_eq "409" "$(st -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW2\",\"username\":\"kai\",\"password\":\"$NEW_PASS\"}" "$GATEWAY_URL/v1/invitations/accept")"

# Cleanup — remove the member + edge + cards + invites + Keycloak login created.
cleanup

print_summary
