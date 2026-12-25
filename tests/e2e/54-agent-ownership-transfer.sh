#!/usr/bin/env bash
# 54 — Agent ownership transfer by nomination (ADR-0109, #235).
#
# The input mechanism ADR-0106 parked: a partner offers their OWN agent up to
# become collective-owned; a collective admin approves. Same two-party shape as
# partner-membership nominations (FR63), about an agent.
#
#   1. The owner (Sam) nominates their partner-owned agent — agent:edit @ their
#      workspace is the gate. A non-owner can't.
#   2. The review queue (/v1/ownership-transfers) is collective-admin only — a
#      plain partner is refused; Kai (admin) sees it.
#   3. Approval is collective-admin only; it FLIPS the same row to
#      owner_scope='collective' (NULL owner_partner/workspace_id), keeps the
#      agent's ACLs, and the agent leaves the owner's workspace.
#   4. Name-collision guard — once a collective agent of that name exists, a
#      same-named partner copy (ADR-0095) can't even be nominated (409 up front).
#   5. Decline leaves the agent partner-owned, untouched.
#   6. Private-agent guard (#257, ADR-0128) — a private agent (no open/collective
#      ACL) is refused at nominate without an explicit confirm_expose; with it the
#      promotion proceeds, and afterward the agent is STILL closed (no open/
#      collective grant appears) and non-invokable by another partner. Promotion
#      never, by itself, confers visibility.
#
# Kai is a collective admin (seed); Sam + Noor are plain partners.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

get()  { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }
post() { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
put()  { curl -s --max-time 5 -X PUT  -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }
post_status() { curl -s -o /dev/null -w "%{http_code}" --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "${3:-}" "$2"; }

echo "===  Tutorial 54 — Agent ownership transfer by nomination (ADR-0109)  ==="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)

COLLECTIVE="c0"
CID="0c000000-0000-0000-0000-000000000000"

# Idempotency: this test's namespace is e2e-c54-* — clear any leftover rows from
# a prior run (agent_nominations + agent_acls cascade on agent delete) so a
# re-run on a non-reset DB starts clean without touching seed data.
psql_exec -c "DELETE FROM agents WHERE collective_id='$CID' AND name LIKE 'e2e-c54-%';" >/dev/null 2>&1

# ── Set-up: Sam owns a partner agent with a non-trivial ACL ────────────────
AGENT_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" \
  '{"name":"e2e-c54-promote-me","classification":"assistant"}')" "['agent_id']")
# Give it an ACL so we can prove ACLs are retained across the ownership flip.
put "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls" \
  '{"acls":[{"subject":"open","level":"full"}]}' >/dev/null

step "T54.1" "A non-owner (Noor) cannot nominate Sam's agent"
NOPE=$(post_status "$NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/ownership-transfers" '{"is_template":false}')
assert_eq "403" "$NOPE"

step "T54.2" "The owner (Sam) nominates their agent as a shared singleton"
NOM=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/ownership-transfers" \
  '{"is_template":false,"rationale":"belongs to everyone"}')
NOM_ID=$(jpath "$NOM" "['nomination_id']")
assert_nonempty "$NOM_ID"

step "T54.2b" "The owner's agent now reads as under review (pending nomination remembered)"
PENDING=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/ownership-transfers")
PSTATUS=$(jpython "$PENDING" "(d.get('nomination') or {}).get('status','MISSING')")
assert_eq "pending" "$PSTATUS"

step "T54.3" "Re-nominating the same agent is refused — one open nomination per agent"
DUP=$(post_status "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/ownership-transfers" '{"is_template":false}')
assert_eq "409" "$DUP"

step "T54.4" "A plain partner (Noor) cannot see the agent-nomination queue"
QUEUE_STATUS=$(curl -s -o /dev/null -w "%{http_code}" -H "Authorization: Bearer $NOOR_TOKEN" \
  "$REGISTRY_URL/v1/ownership-transfers?status=pending")
assert_eq "403" "$QUEUE_STATUS"

step "T54.5" "The collective admin (Kai) sees the nomination in the queue (with the agent_id a reviewer needs)"
# GET /v1/ownership-transfers is a bare array (ADR-0139), not a {agent_nominations: [...]} envelope.
QUEUE=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/ownership-transfers?status=pending")
SEEN=$(jpython "$QUEUE" "any(n.get('nomination_id')=='$NOM_ID' and n.get('agent_id')=='$AGENT_ID' and n.get('agent_name')=='e2e-c54-promote-me' for n in d)")
assert_eq "True" "$SEEN"

step "T54.6" "A non-admin (Sam) cannot approve the nomination"
SAM_APPROVE=$(post_status "$SAM_TOKEN" "$REGISTRY_URL/v1/ownership-transfers/$NOM_ID/approve")
assert_eq "403" "$SAM_APPROVE"

step "T54.7" "Kai approves — the response confirms collective ownership"
APPROVE=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/ownership-transfers/$NOM_ID/approve")
assert_eq "collective" "$(jpath "$APPROVE" "['owner_scope']")"

step "T54.8" "  …the agent is now owner_scope=collective with no owner in /v1/agents"
LIST=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")
SCOPE=$(jpython "$LIST" "next((a.get('owner_scope') for a in d if a.get('agent_id')=='$AGENT_ID'), 'MISSING')")
assert_eq "collective" "$SCOPE"

step "T54.9" "  …and it has left Sam's workspace agent list"
WS=$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents?collective_id=$COLLECTIVE")
IN_WS=$(jpython "$WS" "any(a.get('agent_id')=='$AGENT_ID' for a in d.get('agents',[]))")
assert_eq "False" "$IN_WS"

step "T54.10" "  …its ACLs are retained across the flip (open=full survives)"
ACLS=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls?collective_id=$COLLECTIVE")
KEPT=$(jpython "$ACLS" "any(a.get('subject')=='open' and a.get('level')=='full' for a in d.get('acls',[]))")
assert_eq "True" "$KEPT"

step "T54.10b" "  …the collective workspace lists it as owned by the collective (the agent page reads this)"
# No member holds a role on the collective workspace, so the listing is closed to
# everyone today; grant Kai one for the length of this read.
psql_exec -c "INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT p.id, r.id, 'workspace', w.id, w.collective_id FROM partners p, roles r, workspaces w
  WHERE p.collective_id='$CID' AND p.username='kai' AND r.slug='workspace.owner' AND r.collective_id IS NULL
    AND w.collective_id='$CID' AND w.slug='__collective__';" >/dev/null 2>&1
CWS=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/__collective__/agents?collective_id=$COLLECTIVE")
psql_exec -c "DELETE FROM role_assignments WHERE scope_id IN (SELECT id FROM workspaces WHERE collective_id='$CID' AND slug='__collective__');" >/dev/null 2>&1
CWS_SCOPE=$(jpython "$CWS" "next((a.get('owner_scope') for a in d.get('agents',[]) if a.get('agent_id')=='$AGENT_ID'), 'MISSING')")
assert_eq "collective" "$CWS_SCOPE"

step "T54.10c" "  …a question to it is refused, not failed: there is no owner to answer"
assert_eq "409" "$(post_status "$SAM_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$AGENT_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"why?\"}}")"

step "T54.10d" "  …and so is a review"
assert_eq "409" "$(post_status "$SAM_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$AGENT_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"t\",\"text\":\"x\"}}")"

step "T54.11" "Name-collision guard — a same-named copy of the now-collective agent can't be nominated"
# e2e-c54-promote-me is collective-owned now (T54.7); Sam making a fresh copy of
# that name (as the template-seed path would, ADR-0095) can't nominate it — the
# name is already represented, so the gate refuses up front (409), not at approve.
CLASH_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" \
  '{"name":"e2e-c54-promote-me","classification":"assistant"}')" "['agent_id']")
CLASH_STATUS=$(post_status "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$CLASH_ID/ownership-transfers" '{"is_template":false}')
assert_eq "409" "$CLASH_STATUS"

step "T54.12" "Decline leaves the agent partner-owned"
DEC_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" \
  '{"name":"e2e-c54-decline-me","classification":"assistant"}')" "['agent_id']")
# Shared so the #257 privacy guard doesn't gate this decline test on confirmation.
put "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$DEC_ID/acls" \
  '{"acls":[{"subject":"open","level":"full"}]}' >/dev/null
DEC_NOM=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$DEC_ID/ownership-transfers" '{"is_template":false}')" "['nomination_id']")
post "$KAI_TOKEN" "$REGISTRY_URL/v1/ownership-transfers/$DEC_NOM/decline" >/dev/null
DEC_SCOPE=$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/agents?collective_id=$COLLECTIVE")" \
  "next((a.get('owner_scope') for a in d if a.get('agent_id')=='$DEC_ID'), 'MISSING')")
assert_eq "partner" "$DEC_SCOPE"

# ── Private-agent promotion guard (#257, ADR-0128) ─────────────────────────
# A private agent has no open/collective ACL — owner-only. Promoting one must be
# a conscious choice, and must never, by itself, make it viewable/invokable.
PRIV_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/agents" \
  '{"name":"e2e-c54-private-me","classification":"assistant"}')" "['agent_id']")
# Deliberately set NO ACL — the agent stays owner-only (private).

step "T54.13" "A private agent can't be nominated without explicit exposure confirmation"
PRIV_REFUSE=$(post_status "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$PRIV_ID/ownership-transfers" '{"is_template":false}')
assert_eq "409" "$PRIV_REFUSE"

step "T54.13b" "  …and the refusal names the confirmation the client must send"
PRIV_REFUSE_BODY=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$PRIV_ID/ownership-transfers" '{"is_template":false}')
assert_eq "confirm_expose" "$(jpath "$PRIV_REFUSE_BODY" "['confirm_required']")"

step "T54.14" "With confirm_expose, the owner can knowingly nominate the private agent"
PRIV_NOM=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/agents/$PRIV_ID/ownership-transfers" \
  '{"is_template":false,"confirm_expose":true,"rationale":"i understand this offers it up"}')
PRIV_NOM_ID=$(jpath "$PRIV_NOM" "['nomination_id']")
assert_nonempty "$PRIV_NOM_ID"

step "T54.15" "Kai approves the private agent's nomination"
PRIV_APPROVE=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/ownership-transfers/$PRIV_NOM_ID/approve")
assert_eq "collective" "$(jpath "$PRIV_APPROVE" "['owner_scope']")"

step "T54.16" "  …promotion did NOT widen its ACLs — still no open/collective grant"
PRIV_ACLS=$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/agents/$PRIV_ID/acls?collective_id=$COLLECTIVE")
STILL_CLOSED=$(jpython "$PRIV_ACLS" "not any(a.get('subject') in ('open','collective') for a in d.get('acls',[]))")
assert_eq "True" "$STILL_CLOSED"

step "T54.17" "  …and the promoted private agent is non-invokable by another partner"
PRIV_ACCESS=$(get "$NOOR_TOKEN" "$REGISTRY_URL/v1/agents/$PRIV_ID/access?collective_id=$COLLECTIVE")
assert_eq "False" "$(jpython "$PRIV_ACCESS" "str(d.get('access',{}).get('allowed', True))")"

# ── Tidy-up: remove this test's agents (cascades nominations + ACLs) ───────
psql_exec -c "DELETE FROM agents WHERE collective_id='$CID' AND name LIKE 'e2e-c54-%';" >/dev/null 2>&1

print_summary
