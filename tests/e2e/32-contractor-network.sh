#!/usr/bin/env bash
# 32 — Contractor cards + durable Associates (ADR-0077; FR5-8/FR58/FR63/FR64/FR72/FR77/FR78).
#
# The model in two rules:
#   - a card is a CONTACT, not a user (no identity, no credentials, no ACLs);
#   - access rides on the WORK, the relationship rides on TRUST.
#
# Walks the new model end to end through the real services:
#   - Sam curates a rolodex: create a contractor card (FR6/FR8), list, annotate, edit
#   - Bring on board: strike the FR72 invite FROM the card → anonymous self-named
#     activation (ADR-0069) mints the partner row + member session token, the durable
#     tier='associate' edge, and flips the card to 'converted' linked to the member
#   - The Associate's face: GET /v1/me/introducer + a member-scoped project list
#   - A 2-party project (Sam + the Associate as project.member)
#   - Share Sam's agent into it (bounded) → the Associate can exercise the ACL reach;
#     the agent_acls grant + project_shares mirror + acl_changes audit all exist
#   - Archive the project → the share's ACL row is GONE, the audit recorded the
#     revoke, but the associate EDGE SURVIVES (access rides on the work)
#   - Re-grant in a NEW project works (the deliberate re-engagement friction)
#   - Nominate Associate → Partner (FR63) still works, admin-approve provisions a ws
#   - Explicit removal: DELETE the edge → cascade-revoke (introducer's live shares
#     revoked, memberships in introducer's projects gone, partners row kept)
#   - Negatives: a card grants nothing; share-to-a-non-member rejected; a second
#     Partner cannot see the first's rolodex; a card cannot be brought on board twice.
#
# Requires the full stack on a FRESH database (the schema adds contractor_cards,
# project_shares, the associate-only network edge, and card-struck invitations).
# Member-token trust needs the gateway's JWKS reachable by the registry (ADR-0045).
#
# Teardown leaves no residue: every card / edge / project / share / invitation /
# minted member this run created is removed at the end (and pre-cleaned up front so
# a re-run is deterministic), mirroring scripts 13/31/46.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 32 — Contractor cards + durable Associates  ==========="

SAM_ID="00000000-0000-0000-0000-000000000003"   # the introducing Partner
# Two associates exercise the two mutually-exclusive terminal acts on a durable
# edge: ASSOC (the florist) is explicitly REMOVED; ASSOC2 (the bookkeeper) is NOMINATED →
# Partner (approval dissolves the edge too, ADR-0077). Keeping them separate lets
# the script cover both without one consuming the other.
ASSOC_USER="e2e_dev"                              # associate A — explicit removal path
ASSOC2_USER="e2e_alex"                            # associate B — nomination → Partner path
CARD_NAME="Dev the Florist"
CARD2_NAME="Alex the Bookkeeper"
P1_SLUG="e2e-c32-job-a"                           # first 2-party project
P2_SLUG="e2e-c32-job-b"                           # re-engagement project

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

# authed body helpers
get()  { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }
post() { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$2"; }
del()  { curl -s --max-time 5 -X DELETE -H "Authorization: Bearer $1" "$2"; }
st()   { http_status "$@"; }

# ---- pre-clean residue from a prior run (deterministic re-run) --------------
# Order: this run's projects (shares → acls → memberships → rows), the shared
# agent (acls → audit → project_agents → agent), then each minted Associate's
# edges/messages/nominations/memberships/workspace/cards/invites, then the
# partner row. Tolerant of partial prior runs.
cleanup_associate() {
  local user="$1" cardname="$2" aid
  aid=$(psql_exec -c "SELECT id FROM partners WHERE username='$user';" | tr -d ' ')
  if [ -n "$aid" ]; then
    psql_exec -c "DELETE FROM messages WHERE edge_id IN (SELECT id FROM network_membership WHERE member_partner_id='$aid');" >/dev/null 2>&1
    psql_exec -c "DELETE FROM nominations WHERE associate_partner_id='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM network_membership WHERE member_partner_id='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM role_assignments WHERE partner_id='$aid';" >/dev/null 2>&1
    # ADR-0095: promotion seeds template copies into the new workspace — they
    # must go before the workspace (FK) or the delete silently no-ops.
    psql_exec -c "DELETE FROM agents WHERE owner_partner='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM workspaces WHERE slug='$user';" >/dev/null 2>&1
  fi
  psql_exec -c "DELETE FROM invitations WHERE card_id IN (SELECT id FROM contractor_cards WHERE owner_partner_id='$SAM_ID' AND name='$cardname');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM contractor_cards WHERE owner_partner_id='$SAM_ID' AND name='$cardname';" >/dev/null 2>&1
  if [ -n "$aid" ]; then
    psql_exec -c "DELETE FROM partners WHERE id='$aid';" >/dev/null 2>&1
  fi
  kc_delete_user "c0" "$user"   # ADR-0121: free the Keycloak login on re-run
}
cleanup() {
  psql_exec -c "DELETE FROM project_shares WHERE project_id IN (SELECT id FROM projects WHERE slug IN ('$P1_SLUG','$P2_SLUG'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM agent_acls WHERE agent_id IN (SELECT id FROM agents WHERE name='e2e-c32-helper');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM acl_changes WHERE agent_id IN (SELECT id FROM agents WHERE name='e2e-c32-helper');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM project_agents WHERE agent_id IN (SELECT id FROM agents WHERE name='e2e-c32-helper');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id IN (SELECT id FROM projects WHERE slug IN ('$P1_SLUG','$P2_SLUG'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM projects WHERE slug IN ('$P1_SLUG','$P2_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM agents WHERE name='e2e-c32-helper' AND owner_partner='$SAM_ID';" >/dev/null 2>&1
  cleanup_associate "$ASSOC_USER"  "$CARD_NAME"
  cleanup_associate "$ASSOC2_USER" "$CARD2_NAME"
}
cleanup

step "T32.0" "Sam, Noor, and Kai acquire tokens"
if [ -n "$SAM_TOKEN" ] && [ -n "$NOOR_TOKEN" ] && [ -n "$KAI_TOKEN" ]; then pass; else fail "token fetch failed"; fi

# ---- curate the rolodex (FR6/FR8) — a card is a contact, not a user --------

step "T32.1" "Sam adds a contractor card to his rolodex (FR8 profile material)"
CARD=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/cards" \
  "{\"name\":\"$CARD_NAME\",\"skills\":[\"floristry\",\"styling\"],\"contact\":\"dev@example.com\",\"annotation\":\"recommended by a client\"}")
assert_eq "ok" "$(jpath "$CARD" "['status']")"
CARD_ID=$(jpath "$CARD" "['card_id']")
assert_nonempty "$CARD_ID"

step "T32.2" "The rolodex lists the card as active, with no linked member (a card is not a user)"
CARDS=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/cards")
# GET /v1/workspaces/{slug}/cards is a bare array (ADR-0139), not a {cards: [...]} envelope.
HAS=$(jpython "$CARDS" "any(c['card_id']==\"$CARD_ID\" and c['status']=='active' and not c.get('member_username') for c in d)")
assert_eq "True" "$HAS"

step "T32.3" "A card grants nothing — creating it mints NO network edge"
assert_eq "0" "$(psql_count "network_membership nm JOIN contractor_cards c ON c.member_partner_id=nm.member_partner_id WHERE c.id='$CARD_ID'")"

step "T32.4" "Sam edits the card (skills)"
assert_eq "200" "$(st -X PATCH -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"name\":\"$CARD_NAME\",\"skills\":[\"floristry\",\"styling\",\"planting\"],\"contact\":\"dev@example.com\",\"annotation\":\"recommended by a client\"}" \
  "$REGISTRY_URL/v1/cards/$CARD_ID")"

step "T32.5" "A second Partner (Noor) cannot see Sam's rolodex — 403 (network:manage is owner-scoped)"
assert_eq "403" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/cards")"

# ---- bring on board (FR64/FR72) — card becomes a durable Associate ---------

step "T32.6" "Sam strikes the invite FROM the card (bring on board; owner-only network:invite)"
INV=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/invitations" "{\"card_id\":\"$CARD_ID\"}")
RAW_TOKEN=$(jpath "$INV" "['token']")
assert_nonempty "$RAW_TOKEN"

step "T32.7" "Noor (not the owner) cannot bring a card on board — 403"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"card_id\":\"$CARD_ID\"}" "$REGISTRY_URL/v1/workspaces/sam/invitations")"

step "T32.8" "The contact self-names + sets a password on activation → a real Keycloak login (ADR-0121)"
ASSOC_PASS="dev-florist-pw-e2e"
ACCEPT=$(curl -s --max-time 10 -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW_TOKEN\",\"username\":\"$ASSOC_USER\",\"display_name\":\"Dev (Floristry)\",\"password\":\"$ASSOC_PASS\"}" \
  "$GATEWAY_URL/v1/invitations/accept")
ASSOC_ID=$(jpath "$ACCEPT" "['partner_id']")
MEMBER_TOKEN=$(acquire_token "$ASSOC_USER" "$ASSOC_PASS")   # log in via Keycloak
assert_nonempty "$MEMBER_TOKEN"

step "T32.9" "The minted member is an associate (the only invited tier now, ADR-0077)"
assert_eq "associate" "$(jpath "$ACCEPT" "['tier']")"

step "T32.10" "A durable tier='associate' edge now exists, introduced by Sam"
assert_eq "1" "$(psql_count "network_membership WHERE member_partner_id='$ASSOC_ID' AND introducer_partner_id='$SAM_ID' AND tier='associate' AND status='active'")"

step "T32.11" "The card flipped to 'converted' and links the minted member"
CARDS2=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/cards")
# GET /v1/workspaces/{slug}/cards is a bare array (ADR-0139), not a {cards: [...]} envelope.
HAS=$(jpython "$CARDS2" "any(c['card_id']==\"$CARD_ID\" and c['status']=='converted' and c.get('member_username')==\"$ASSOC_USER\" for c in d)")
assert_eq "True" "$HAS"

step "T32.12" "The same card cannot be brought on board twice — 409 (it is converted)"
assert_eq "409" "$(st -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"card_id\":\"$CARD_ID\"}" "$REGISTRY_URL/v1/workspaces/sam/invitations")"

# ---- the Associate's face (ADR-0077 §5) ------------------------------------

step "T32.13" "The Associate reads who brought them on board (GET /v1/me/introducer)"
INTRO=$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/me/introducer")
assert_eq "sam" "$(jpath "$INTRO" "['username']")"

step "T32.14" "The member token works against the GATEWAY too (notifications)"
assert_eq "200" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$GATEWAY_URL/v1/notifications")"

step "T32.15" "Before any project, the Associate's member-scoped project list is empty"
assert_eq "0" "$(jpython "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/projects")" "len(d['projects'])")"

# ---- a 2-party project: 'work from me' (ADR-0073 dial at 2) ----------------

step "T32.16" "Sam creates a 2-party project (becomes project.owner)"
P1=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects" "{\"slug\":\"$P1_SLUG\",\"display_name\":\"Summer gala\"}")
assert_eq "ok" "$(jpath "$P1" "['status']")"

step "T32.17" "Sam adds the Associate as a project member"
assert_eq "ok" "$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P1_SLUG/members" "{\"username\":\"$ASSOC_USER\",\"role_slug\":\"project.member\"}")" "['status']")"

step "T32.18" "The Associate's member-scoped project list now shows the project"
assert_eq "True" "$(jpython "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/projects")" "any(p['slug']==\"$P1_SLUG\" for p in d['projects'])")"

# ---- share an agent into the project (FR7) — access rides on the work ------

step "T32.19" "Sam creates an agent to share (default-deny: no ACL rows yet)"
AGENT=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" '{"name":"e2e-c32-helper","classification":"assistant"}')
AGENT_ID=$(jpath "$AGENT" "['agent_id']")
assert_nonempty "$AGENT_ID"

step "T32.20" "Before sharing, the Associate has NO access to the agent (default deny)"
assert_eq "False" "$(jpath "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/access")" "['access']['allowed']")"

step "T32.21" "Sharing to a NON-member is rejected — 409 (the subject must be a project member)"
assert_eq "409" "$(st -X POST -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$AGENT_ID\",\"member_username\":\"noor\",\"level\":\"bounded\"}" \
  "$REGISTRY_URL/v1/projects/$P1_SLUG/shares")"

step "T32.22" "Sam shares his agent into the project, bounded (FR7)"
assert_eq "ok" "$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P1_SLUG/shares" "{\"agent_id\":\"$AGENT_ID\",\"member_username\":\"$ASSOC_USER\",\"level\":\"bounded\"}")" "['status']")"

step "T32.23" "The share minted a real agent_acls grant for the Associate"
assert_eq "1" "$(psql_count "agent_acls WHERE agent_id='$AGENT_ID' AND subject='partner:$ASSOC_ID' AND level='bounded'")"

step "T32.24" "…mirrored by a project_shares row scoped to this project"
assert_eq "1" "$(psql_count "project_shares ps JOIN projects p ON p.id=ps.project_id WHERE p.slug='$P1_SLUG' AND ps.agent_id='$AGENT_ID' AND ps.subject='partner:$ASSOC_ID'")"

step "T32.25" "…and an ADR-0019 acl_changes audit row recorded the grant"
# GET /v1/agents/{id}/acls/history is a bare array (ADR-0139), not a {agent_id,history: [...]} envelope.
assert_eq "True" "$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls/history")" "any('shared into project' in c.get('reason','') for c in d)")"

step "T32.26" "The Associate can now EXERCISE the shared access (ACL reach resolves to True)"
assert_eq "True" "$(jpath "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/access")" "['access']['allowed']")"

step "T32.27" "The project's shares list reflects exactly that one share"
assert_eq "True" "$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P1_SLUG/shares")" "any(s['agent_id']==\"$AGENT_ID\" and s['member_username']==\"$ASSOC_USER\" for s in d['shares'])")"

# ---- archive the project → shares lapse, the RELATIONSHIP survives ---------

step "T32.28" "Sam archives the project — it cascade-revokes exactly its shares (FR77, re-anchored)"
ARCH=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P1_SLUG/archive" '{}')
assert_eq "ok" "$(jpath "$ARCH" "['status']")"

step "T32.29" "  …it reports the revoked-share count (1)"
assert_eq "1" "$(jpath "$ARCH" "['revoked_shares']")"

step "T32.30" "The share's ACL row is GONE (access died with the project)"
assert_eq "0" "$(psql_count "agent_acls WHERE agent_id='$AGENT_ID' AND subject='partner:$ASSOC_ID'")"

step "T32.31" "  …and the project_shares mirror is gone too"
assert_eq "0" "$(psql_count "project_shares ps JOIN projects p ON p.id=ps.project_id WHERE p.slug='$P1_SLUG'")"

step "T32.32" "The Associate can no longer reach the agent (allowed → False)"
assert_eq "False" "$(jpath "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/access")" "['access']['allowed']")"

step "T32.33" "The audit snapshot recorded the close-revoke (reason names the closed project)"
# GET /v1/agents/{id}/acls/history is a bare array (ADR-0139), not a {agent_id,history: [...]} envelope.
assert_eq "True" "$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls/history")" "any('closed' in c.get('reason','') for c in d)")"

step "T32.34" "But the durable associate EDGE SURVIVES (access rides on the work, not the relationship)"
assert_eq "1" "$(psql_count "network_membership WHERE member_partner_id='$ASSOC_ID' AND introducer_partner_id='$SAM_ID' AND status='active'")"

# ---- re-engagement: a NEW project with fresh grants (deliberate friction) --

step "T32.35" "Re-engaging is a NEW project — Sam creates it and re-adds the Associate"
post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects" "{\"slug\":\"$P2_SLUG\",\"display_name\":\"Winter market\"}" >/dev/null
assert_eq "ok" "$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P2_SLUG/members" "{\"username\":\"$ASSOC_USER\",\"role_slug\":\"project.member\"}")" "['status']")"

step "T32.36" "Sharing again in the new project re-grants access (allowed → True)"
post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P2_SLUG/shares" "{\"agent_id\":\"$AGENT_ID\",\"member_username\":\"$ASSOC_USER\",\"level\":\"bounded\"}" >/dev/null
assert_eq "True" "$(jpath "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/access")" "['access']['allowed']")"

# ---- explicit removal → cascade (the separate, deliberate act on the trust) -
# This is THE headline of ADR-0077: removal is not a side effect of finishing
# work — it is its own act, and it cascade-revokes everything the introducer
# granted. Run it on associate A, with a live share in the re-engagement project.

step "T32.37" "Sam reads the durable edge id from his Associate network list"
# GET /v1/workspaces/{slug}/network is a bare array (ADR-0139), not a {network: [...]} envelope.
EDGE_ID=$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/network")" "next(n['edge_id'] for n in d if n['member_partner_id']==\"$ASSOC_ID\")")
assert_nonempty "$EDGE_ID"

step "T32.38" "Sam removes the Associate — DELETE the edge cascade-revokes his live shares"
REMOVE=$(del "$SAM_TOKEN" "$REGISTRY_URL/v1/network/$EDGE_ID")
assert_eq "ok" "$(jpath "$REMOVE" "['status']")"

step "T32.39" "  …it revoked the live share from the re-engagement project (count 1)"
assert_eq "1" "$(jpath "$REMOVE" "['revoked_shares']")"

step "T32.40" "Removal killed the live ACL — the (now ex-)Associate cannot reach the agent"
assert_eq "False" "$(jpath "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/access")" "['access']['allowed']")"

step "T32.41" "  …and dropped the membership in the introducer's re-engagement project"
assert_eq "0" "$(psql_count "role_assignments ra JOIN projects p ON p.id=ra.scope_id WHERE ra.scope_type='project' AND p.slug='$P2_SLUG' AND ra.partner_id='$ASSOC_ID'")"

step "T32.42" "The edge is now status='removed' (the relationship is over)"
assert_eq "removed" "$(psql_exec -c "SELECT status FROM network_membership WHERE id='$EDGE_ID';" | tr -d ' ')"

step "T32.43" "But the partners row is KEPT for audit/attribution history"
assert_eq "1" "$(psql_count "partners WHERE id='$ASSOC_ID'")"

step "T32.44" "GET /v1/me/introducer now 404s — the removed member has no active inbound edge"
assert_eq "404" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$REGISTRY_URL/v1/me/introducer")"

# ---- nomination → approval (FR63) — Associate → Partner --------------------
# The OTHER terminal act. Approval also dissolves the durable edge (a promoted
# Partner is a peer now), so it runs on a SECOND associate brought on board for
# it — keeping the two end-states from consuming each other.

step "T32.45" "Sam brings a second contact on board (a fresh card → Associate)"
CARD2_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/cards" \
  "{\"name\":\"$CARD2_NAME\",\"skills\":[\"budgeting\"],\"contact\":\"$ASSOC2_USER@e2e.example.com\"}")" "['card_id']")
RAW2=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/invitations" "{\"card_id\":\"$CARD2_ID\"}")" "['token']")
ASSOC2_PASS="alex-pw-e2e"
curl -s -o /dev/null --max-time 10 -X POST -H 'Content-Type: application/json' \
  -d "{\"token\":\"$RAW2\",\"username\":\"$ASSOC2_USER\",\"display_name\":\"Alex (Budgeting)\",\"password\":\"$ASSOC2_PASS\"}" \
  "$GATEWAY_URL/v1/invitations/accept"
MEMBER2_TOKEN=$(acquire_token "$ASSOC2_USER" "$ASSOC2_PASS")   # log in via Keycloak
assert_nonempty "$MEMBER2_TOKEN"

step "T32.45b" "An Associate cannot be given a collective-wide role — 403"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"role_slug":"collective.admin","scope_type":"collective"}' "$REGISTRY_URL/v1/partners/$ASSOC2_USER/roles")"

step "T32.46" "Sam nominates that Associate for full Partner membership (FR63)"
NOM_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/nominations" "{\"username\":\"$ASSOC2_USER\",\"rationale\":\"ready to run their own workspace\"}")" "['nomination_id']")
assert_nonempty "$NOM_ID"

step "T32.47" "Noor (not a collective admin) cannot approve — 403"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/nominations/$NOM_ID/approve")"

step "T32.48" "Kai (collective admin) approves — the Associate is promoted to Partner"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/nominations/$NOM_ID/approve")"

step "T32.48b" "  …and can now hold a collective-wide role, which an Associate cannot"
ROLE_URL="$REGISTRY_URL/v1/partners/$ASSOC2_USER/roles"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" -H 'Content-Type: application/json' \
  -d '{"role_slug":"collective.admin","scope_type":"collective"}' "$ROLE_URL")"
del "$KAI_TOKEN" "$ROLE_URL/collective.admin?scope_type=collective" >/dev/null

step "T32.49" "The new Partner now owns a provisioned workspace"
assert_eq "200" "$(st -H "Authorization: Bearer $MEMBER2_TOKEN" "$REGISTRY_URL/v1/workspaces/$ASSOC2_USER")"

step "T32.49b" "  …seeded with their own template copies (ADR-0095 copy-on-create)"
WS_AGENTS=$(curl -s -H "Authorization: Bearer $MEMBER2_TOKEN" "$REGISTRY_URL/v1/workspaces/$ASSOC2_USER/agents")
HAS_COPIES=$(jpython "$WS_AGENTS" "all(n in [a['name'] for a in d.get('agents',[])] for n in ['tell-me-a-joke','tell-me-a-secret'])")
assert_eq "True" "$HAS_COPIES"

# ---- teardown — leave no residue -------------------------------------------
cleanup

print_summary
