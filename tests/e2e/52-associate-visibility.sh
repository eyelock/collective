#!/usr/bin/env bash
# 52 — Relationship-scoped associate visibility (ADR-0099).
#
# The model in one rule, applied symmetrically:
#   member A sees Associate B iff A introduced B, or A and B share an ACTIVE
#   project. Otherwise B does not exist for A — no /v1/members row, no agents,
#   no context to open. Lapse freezes (history still names them); only the
#   introducer's removal ends the relationship.
#
# Walks the rule end to end through the real services:
#   - Sam brings a contact on board (the c32 crossing, reused as substrate)
#   - Sam sees his Associate in /v1/members; Noor (unrelated Partner) does NOT
#   - The Associate's view is symmetric-minimal: introducer yes, Noor no
#   - The Associate's /v1/agents is EMPTY until something is shared
#   - Container verbs are Partner-only: the Associate cannot create a project
#   - Forums are a Partner surface: the member token gets 403 at the gateway
#   - Only the introducer pulls their Associate into projects — Noor's add 403s
#   - Initiation guard: Noor cannot open a consultancy with an invisible member
#   - A shared ACTIVE project flips visibility on, both directions
#   - An 'open' ACL does NOT admit an Associate — only grants minted FOR them
#   - Archive lapses it all again — and /v1/members/names still resolves the
#     lapsed counterparty (history is frozen, not erased)
#   - Removal makes the member 'former': hidden even from the introducer's list
#
# Requires the full stack on a FRESH database. Teardown mirrors script 32.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 52 — Relationship-scoped associate visibility  ========="

SAM_ID="00000000-0000-0000-0000-000000000003"     # the introducing Partner
ASSOC_USER="e2e_c52_hana"
CARD_NAME="Hana the Planner"
ASSOC2_USER="e2e_c52_ravi"                         # bubble-mate (same introducer)
CARD2_NAME="Ravi the Designer"
P_SLUG="e2e-c52-fitout"                            # Sam's project (the meeting place)
PN_SLUG="e2e-c52-noors"                            # Noor's project (the failed pull-in)
AGENT_NAME="e2e-c52-helper"                        # shared into the project
OPEN_AGENT_NAME="e2e-c52-open"                     # 'open' ACL — must NOT admit her
FORUM_SLUG="e2e-c52-forum"                         # the quick-intro stage

SAM_TOKEN=$(acquire_token sam dev)
NOOR_TOKEN=$(acquire_token noor dev)

get()  { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }
post() { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$2"; }
del()  { curl -s --max-time 5 -X DELETE -H "Authorization: Bearer $1" "$2"; }
st()   { http_status "$@"; }

# ---- pre-clean residue from a prior run (deterministic re-run) --------------
cleanup_assoc() {
  local user="$1" cardname="$2" aid
  aid=$(psql_exec -c "SELECT id FROM partners WHERE username='$user';" | tr -d ' ')
  if [ -n "$aid" ]; then
    psql_exec -c "DELETE FROM messages WHERE edge_id IN (SELECT id FROM network_membership WHERE member_partner_id='$aid');" >/dev/null 2>&1
    psql_exec -c "DELETE FROM nominations WHERE associate_partner_id='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM network_membership WHERE member_partner_id='$aid';" >/dev/null 2>&1
    psql_exec -c "DELETE FROM role_assignments WHERE partner_id='$aid';" >/dev/null 2>&1
  fi
  psql_exec -c "DELETE FROM invitations WHERE card_id IN (SELECT id FROM contractor_cards WHERE owner_partner_id='$SAM_ID' AND name='$cardname');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM contractor_cards WHERE owner_partner_id='$SAM_ID' AND name='$cardname';" >/dev/null 2>&1
  if [ -n "$aid" ]; then
    psql_exec -c "DELETE FROM partners WHERE id='$aid';" >/dev/null 2>&1
  fi
  kc_delete_user "c0" "$user"   # ADR-0121: free the Keycloak login on re-run
}
cleanup() {
  psql_exec -c "DELETE FROM project_shares WHERE project_id IN (SELECT id FROM projects WHERE slug IN ('$P_SLUG','$PN_SLUG'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM agent_acls WHERE agent_id IN (SELECT id FROM agents WHERE name IN ('$AGENT_NAME','$OPEN_AGENT_NAME'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM acl_changes WHERE agent_id IN (SELECT id FROM agents WHERE name IN ('$AGENT_NAME','$OPEN_AGENT_NAME'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM project_agents WHERE agent_id IN (SELECT id FROM agents WHERE name IN ('$AGENT_NAME','$OPEN_AGENT_NAME'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id IN (SELECT id FROM projects WHERE slug IN ('$P_SLUG','$PN_SLUG'));" >/dev/null 2>&1
  psql_exec -c "DELETE FROM projects WHERE slug IN ('$P_SLUG','$PN_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM agents WHERE name IN ('$AGENT_NAME','$OPEN_AGENT_NAME');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM discussion_participants WHERE discussion_id IN (SELECT d.id FROM discussions d JOIN forums f ON f.id=d.forum_id WHERE f.slug='$FORUM_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM muted_discussions WHERE discussion_id IN (SELECT d.id FROM discussions d JOIN forums f ON f.id=d.forum_id WHERE f.slug='$FORUM_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM discussion_messages WHERE discussion_id IN (SELECT d.id FROM discussions d JOIN forums f ON f.id=d.forum_id WHERE f.slug='$FORUM_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM discussions WHERE forum_id IN (SELECT id FROM forums WHERE slug='$FORUM_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM discussion_members WHERE forum_id IN (SELECT id FROM forums WHERE slug='$FORUM_SLUG');" >/dev/null 2>&1
  psql_exec -c "DELETE FROM forums WHERE slug='$FORUM_SLUG';" >/dev/null 2>&1
  cleanup_assoc "$ASSOC_USER"  "$CARD_NAME"
  cleanup_assoc "$ASSOC2_USER" "$CARD2_NAME"
}
cleanup

# membership helper: does CALLER's /v1/members contain USERNAME?
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
sees() { jpython "$(get "$1" "$REGISTRY_URL/v1/members")" "any(m['username']==\"$2\" for m in d)"; }
names_has() { jpython "$(get "$1" "$REGISTRY_URL/v1/members/names")" "any(n['username']==\"$2\" for n in d['names'])"; }

step "T52.0" "Sam and Noor acquire tokens"
if [ -n "$SAM_TOKEN" ] && [ -n "$NOOR_TOKEN" ]; then pass; else fail "token fetch failed"; fi

# ---- the crossing (c32 substrate): card → invite → Associate ----------------

step "T52.1" "Sam brings a contact on board → a real login (ADR-0121) + a durable edge"
ASSOC_PASS="hana-pw-e2e"
MEMBER_TOKEN=$(onboard_associate "$SAM_TOKEN" sam "$CARD_NAME" "$ASSOC_USER" "$ASSOC_PASS")
ASSOC_ID=$(psql_exec -c "SELECT id FROM partners WHERE username='$ASSOC_USER';" | tr -d ' ')
assert_nonempty "$MEMBER_TOKEN"

# ---- visibility OFF: no relationship, no row --------------------------------

step "T52.2" "Sam (the introducer) sees his Associate in /v1/members"
assert_eq "True" "$(sees "$SAM_TOKEN" "$ASSOC_USER")"

step "T52.3" "Noor (no edge, no shared work) does NOT — the Associate doesn't exist for her"
assert_eq "False" "$(sees "$NOOR_TOKEN" "$ASSOC_USER")"

step "T52.4" "The Associate's view is symmetric-minimal: introducer yes, Noor no"
assert_eq "True"  "$(sees "$MEMBER_TOKEN" "sam")"
assert_eq "False" "$(sees "$MEMBER_TOKEN" "noor")"

step "T52.B1" "Sam brings a bubble-mate on board (same introducer, no shared project)"
MEMBER2_TOKEN=$(onboard_associate "$SAM_TOKEN" sam "$CARD2_NAME" "$ASSOC2_USER" "ravi-pw-e2e")
assert_nonempty "$MEMBER2_TOKEN"

step "T52.B2" "One Partner Bubble: the two associates see each other (ADR-0099 §5)"
assert_eq "True" "$(sees "$MEMBER_TOKEN" "$ASSOC2_USER")"
assert_eq "True" "$(sees "$MEMBER2_TOKEN" "$ASSOC_USER")"

step "T52.B3" "  ...but the bubble has walls: the bubble-mate still sees no unrelated Partner"
assert_eq "False" "$(sees "$MEMBER2_TOKEN" "noor")"
assert_eq "False" "$(sees "$NOOR_TOKEN" "$ASSOC2_USER")"

step "T52.5" "The Associate's /v1/agents is EMPTY — the catalogue is invisible until shared"
assert_eq "0" "$(jpython "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents")" "len(d)")"

# ---- container verbs are Partner-only (ADR-0099 §2) -------------------------

step "T52.6" "The Associate cannot create a project — 403 (containers are Partner-minted)"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $MEMBER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"slug":"e2e-c52-rogue","display_name":"Rogue"}' "$REGISTRY_URL/v1/projects")"

step "T52.7" "Forums are a Partner surface — the member token gets 403 at the gateway"
assert_eq "403" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$GATEWAY_URL/v1/forums")"

step "T52.F1" "The quick intro: Sam starts a discussion @mentioning HIS associate"
FORUM_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/forums" "{\"slug\":\"$FORUM_SLUG\",\"name\":\"Fitout chat\"}")" "['forum_id']")
assert_nonempty "$FORUM_ID"
DISC=$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/forums/$FORUM_ID/discussions" \
  "{\"topic\":\"Planning question\",\"text\":\"@$ASSOC_USER could do this much better than me\"}")
DISC_ID=$(jpath "$DISC" "['discussion_id']")
assert_nonempty "$DISC_ID"

step "T52.F2" "Drawn in: the Associate can read the thread and reply — participation without the surface"
assert_eq "200" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$GATEWAY_URL/v1/discussions/$DISC_ID")"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $MEMBER_TOKEN" -H 'Content-Type: application/json' \
  -d '{"text":"happy to help — sketching options now"}' "$GATEWAY_URL/v1/discussions/$DISC_ID/messages")"

step "T52.F3" "  ...the thread shows in her participating list; the forum surface stays closed (403)"
assert_eq "True" "$(jpython "$(get "$MEMBER_TOKEN" "$GATEWAY_URL/v1/me/discussions")" "any(x['discussion_id']==\"$DISC_ID\" for x in d)")"
assert_eq "403" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$GATEWAY_URL/v1/forums")"

step "T52.F4" "Another partner's mention does NOT draw her in — quick intros are introducer-only"
DISC2_ID=$(jpath "$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/forums/$FORUM_ID/discussions" \
  "{\"topic\":\"Other thread\",\"text\":\"@$ASSOC_USER thoughts?\"}")" "['discussion_id']")
assert_eq "404" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$GATEWAY_URL/v1/discussions/$DISC2_ID")"

step "T52.8" "Only the introducer pulls their Associate into projects — Noor's add 403s"
post "$NOOR_TOKEN" "$REGISTRY_URL/v1/projects" "{\"slug\":\"$PN_SLUG\",\"display_name\":\"Noors job\"}" >/dev/null
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"username\":\"$ASSOC_USER\",\"role_slug\":\"project.member\"}" "$REGISTRY_URL/v1/projects/$PN_SLUG/members")"

step "T52.9" "Initiation guard: Noor cannot open a consultancy with a member she cannot see"
NAGENT_ID=$(jpath "$(post "$NOOR_TOKEN" "$REGISTRY_URL/v1/workspaces/noor/agents" '{"name":"e2e-c52-noors-agent","classification":"assistant"}')" "['agent_id']")
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$NAGENT_ID\",\"engagement_level\":\"consultancy\",\"payload\":{\"client_partner\":\"$ASSOC_ID\",\"topic\":\"planning advice\",\"scope\":\"one session\",\"compensation_amount\":\"100.00\"}}" \
  "$GATEWAY_URL/v1/interactions")"
psql_exec -c "DELETE FROM agents WHERE id='$NAGENT_ID';" >/dev/null 2>&1

# ---- shared ACTIVE project: visibility ON, both directions ------------------

step "T52.10" "Sam's project pulls Noor and the Associate into shared ongoing work"
post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects" "{\"slug\":\"$P_SLUG\",\"display_name\":\"Office fitout\"}" >/dev/null
assert_eq "ok" "$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P_SLUG/members" "{\"username\":\"noor\",\"role_slug\":\"project.member\"}")" "['status']")"
assert_eq "ok" "$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P_SLUG/members" "{\"username\":\"$ASSOC_USER\",\"role_slug\":\"project.member\"}")" "['status']")"

step "T52.11" "Now Noor sees the Associate — and the Associate sees Noor (one rule, both ways)"
assert_eq "True" "$(sees "$NOOR_TOKEN" "$ASSOC_USER")"
assert_eq "True" "$(sees "$MEMBER_TOKEN" "noor")"

step "T52.12" "A share minted FOR her makes that one agent visible in /v1/agents"
AGENT_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" "{\"name\":\"$AGENT_NAME\",\"classification\":\"assistant\"}")" "['agent_id']")
post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P_SLUG/shares" "{\"agent_id\":\"$AGENT_ID\",\"member_username\":\"$ASSOC_USER\",\"level\":\"bounded\"}" >/dev/null
AGENTS=$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents")
assert_eq "1" "$(jpython "$AGENTS" "len(d)")"
assert_eq "True" "$(jpython "$AGENTS" "d[0]['name']==\"$AGENT_NAME\"")"
# …readable by id, without the prompt or runtime address: a share lets her ask it.
for path in "$AGENT_ID" "$AGENT_ID/access"; do
  assert_eq "False" "$(jpython "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$path")" "any(k in d.get('agent', d) for k in ('system_prompt','runtime_url'))")"
done

step "T52.13" "An 'open' ACL does NOT admit an Associate — only grants minted for them do"
OPEN_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" "{\"name\":\"$OPEN_AGENT_NAME\",\"classification\":\"assistant\"}")" "['agent_id']")
curl -s --max-time 5 -X PUT -H "Authorization: Bearer $SAM_TOKEN" -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' "$REGISTRY_URL/v1/agents/$OPEN_ID/acls" >/dev/null
assert_eq "True"  "$(jpath "$(get "$NOOR_TOKEN"   "$REGISTRY_URL/v1/agents/$OPEN_ID/access")" "['access']['allowed']")"
assert_eq "404" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$OPEN_ID/access")"
assert_eq "404" "$(st -H "Authorization: Bearer $MEMBER_TOKEN" "$REGISTRY_URL/v1/agents/$OPEN_ID")"

# ---- archive: lapse freezes, it does not erase -------------------------------

step "T52.14" "Archiving the project lapses visibility again, both directions"
post "$SAM_TOKEN" "$REGISTRY_URL/v1/projects/$P_SLUG/archive" '{}' >/dev/null
assert_eq "False" "$(sees "$NOOR_TOKEN" "$ASSOC_USER")"
assert_eq "False" "$(sees "$MEMBER_TOKEN" "noor")"

step "T52.15" "…and the shared agent dropped out of her /v1/agents (shares died with the project)"
assert_eq "0" "$(jpython "$(get "$MEMBER_TOKEN" "$REGISTRY_URL/v1/agents")" "len(d)")"

step "T52.16" "History still NAMES the lapsed counterparty — /v1/members/names resolves both ways"
assert_eq "True" "$(names_has "$NOOR_TOKEN" "$ASSOC_USER")"
assert_eq "True" "$(names_has "$MEMBER_TOKEN" "noor")"

step "T52.17" "The introducer's view is durable — Sam still sees his Associate between projects"
assert_eq "True" "$(sees "$SAM_TOKEN" "$ASSOC_USER")"

# ---- removal: 'former' members are hidden everywhere -------------------------

step "T52.18" "Sam removes the edge — the (now former) member leaves even HIS /v1/members"
# GET /v1/workspaces/{slug}/network is a bare array (ADR-0139), not a {network: [...]} envelope.
EDGE_ID=$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/network")" "next(n['edge_id'] for n in d if n['member_partner_id']==\"$ASSOC_ID\")")
del "$SAM_TOKEN" "$REGISTRY_URL/v1/network/$EDGE_ID" >/dev/null
assert_eq "False" "$(sees "$SAM_TOKEN" "$ASSOC_USER")"
assert_eq "False" "$(sees "$MEMBER2_TOKEN" "$ASSOC_USER")"   # the bubble forgets her too

step "T52.19" "…but the partners row is kept, and names still resolve for history (audit survives)"
assert_eq "1" "$(psql_count "partners WHERE id='$ASSOC_ID'")"
assert_eq "True" "$(names_has "$SAM_TOKEN" "$ASSOC_USER")"

# ---- teardown ----------------------------------------------------------------
cleanup

print_summary
