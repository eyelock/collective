#!/usr/bin/env bash
# 67 — Member offboarding (ADR-0142). Proves the deactivate / reactivate /
# purge paths from gateway → registry, exercised via the API directly:
#
#   T67.01  Non-admin cannot deactivate (403)
#   T67.01b An unknown reason → 400, and nothing changes
#   T67.02  Admin deactivates a member → 200; deactivated_at stamped
#   T67.03  Deactivated member hidden from /v1/members (non-admin view)
#   T67.04  Deactivated member visible on /v1/admin/members (admin view)
#   T67.05  Cannot deactivate self (403)
#   T67.06  Already-deactivated → 409 (idempotency guard)
#   T67.07  Admin reactivates the member → 200; deactivated_at cleared
#   T67.08  Reactivated member visible on /v1/members again
#   T67.09  Purge blocked when member has history (409)
#   T67.09b Purge blocked when member owns an agent — FK-violation fallback,
#           not a pre-checked table (409, not 500)
#   T67.10  Purge succeeds for a never-activated orphan (200)
#   T67.11  Purged member absent from admin members list
#
# ADR-0144 freeze/hide sweep — every surface that must apply the shared
# isDeactivated predicate (services/registry/offboard_predicate.go):
#   T67.12  Workspace member list hides a deactivated member (non-admin)
#   T67.13  Workspace member list shows the deactivated member badged (admin)
#   T67.14  Project member list hides a deactivated member (non-admin)
#   T67.15  Project member list shows the deactivated member badged (admin)
#   T67.16  Network edge is NOT hidden — shown frozen (deactivated_at set)
#   T67.17  Member directory (/v1/members) still hides the deactivated
#           partner — the same predicate backs the profile-404, costs-picker,
#           and Discover-owner-filter surfaces, which all read this endpoint
#
# Long-lived tokens of a deactivated member (ADR-0144):
#   T67.18  Before deactivation: access token and calendar feed both work
#   T67.19  Deactivated: access token → 401 on info/refs, git-upload-pack, ZIP
#   T67.20  Deactivated: calendar feed → same 404 as an unknown one
#   T67.21  A refused access token does not update last_used_at
#   T67.22  Reactivated: access token and calendar feed work again
#
# Deactivation with an approval waiting on the member (ADR-0144):
#   T67.23  A deactivation that fails part-way keeps none of its changes
#   T67.24  Trying again → 200; member marked, approval stopped by the admin
#   T67.25  The person who asked is notified once; asking again is refused and
#           nothing is queued
#
# A deactivated admin whose access token has not expired (ADR-0015, ADR-0144):
#   T67.26  Refused admin actions, the platform model admin role included
#   T67.27  Cannot reactivate their own account, deactivated or not
#   T67.28  Reactivated by another admin: the rights are back
#   T67.29  A deactivated member's agent still answers
#
# Email from a deactivated member's linked address (ADR-0144):
#   T67.30  A review reply, a question answer and a discussion reply are refused
#   T67.31  Each is recorded as rejected and adds nothing
#   T67.32  Reactivated: a review reply and a question answer are accepted
#
# A deactivated member's live token, at every service (ADR-0144):
#   T67.36  Before deactivation: it works
#   T67.37  Deactivated: 401 everywhere, and nothing is written
#   T67.38  Reactivated: the same token works again
#
# A deactivated member's personal integrations (ADR-0144). A collective-owned
# integration is the control. The calendar steps need a gateway started with a
# short SCHEDULE_POLL_INTERVAL (2s, as CI does):
#   T67.39  Before deactivation: webhook in, message out, calendar fetched
#   T67.40  Deactivated: webhook refused, nothing sent, calendar not fetched
#   T67.41  Deactivated: the collective-owned integration still works
#   T67.42  Reactivated: all three resume
#
# A handle a deactivated member holds, released by a collective admin:
#   T67.45  Refused to a non-admin (403), and while the member is active (409)
#   T67.46  Deactivated: listed as held; a colleague cannot prove it yet
#   T67.47  Released: the record names the admin, the time and the reason, and
#           releasing again changes nothing. The CLI shows the release
#   T67.48  The colleague proves it and is credited with new comments; the
#           earlier ones stay with the member who left
#   T67.49  Reactivated: the member's link shows not proven
#
# Self-contained: the orphan is created and removed within this chapter.
# Uses kai (collective.admin) and sam (non-admin) from the standard seed.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 67 — Member offboarding (ADR-0142) ====================="

KAI_TOKEN=$(acquire_token kai)
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)
COLLECTIVE="c0"

st()   { curl -s -o /dev/null -w '%{http_code}' "$@"; }
json() { curl -s "$@"; }
get()  { curl -s --max-time 5 -H "Authorization: Bearer $1" "$2"; }
post() { curl -s --max-time 5 -X POST -H "Authorization: Bearer $1" -H 'Content-Type: application/json' -d "$3" "$2"; }

# Resolve partner_id for sam (target of deactivate/reactivate tests).
SAM_ID=$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/sam/profile?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; print(json.load(sys.stdin).get('partner_id',''))")
[ -n "$SAM_ID" ] || { echo "FATAL: could not resolve sam's partner_id"; exit 1; }

# Resolve partner_id for noor (history-bearing, for the blocked-purge test).
NOOR_ID=$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/noor/profile?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; print(json.load(sys.stdin).get('partner_id',''))")
[ -n "$NOOR_ID" ] || { echo "FATAL: could not resolve noor's partner_id"; exit 1; }

# Resolve partner_id for kai (self-action guard test).
KAI_ID=$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/partners/kai/profile?collective_id=$COLLECTIVE" \
  | python3 -c "import json,sys; print(json.load(sys.stdin).get('partner_id',''))")
[ -n "$KAI_ID" ] || { echo "FATAL: could not resolve kai's partner_id"; exit 1; }

GW="$GATEWAY_URL/v1/admin/members"

# ---- deterministic re-run: ensure sam is active at chapter start -----------
psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE id='$SAM_ID';" >/dev/null 2>&1 || true

# ---- orphan partner for the purge test (no KC user, no history) ------------
ORPHAN_USER="e2e-67-orphan"
ORPHAN_ID=$(psql_exec -c \
  "INSERT INTO partners (id, collective_id, username, display_name)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), '$ORPHAN_USER', 'E2E Orphan 67')
   ON CONFLICT (collective_id, username) DO UPDATE SET display_name='E2E Orphan 67'
   RETURNING id;" | head -1 | tr -d ' \n')
[ -n "$ORPHAN_ID" ] || { echo "FATAL: could not create orphan partner"; exit 1; }

PROJECT_SLUG="e2e-67-freeze-hide"

cleanup() {
  # Reactivate sam through the GATEWAY (not just the DB column) — the freeze/hide
  # sweep re-deactivates sam via the real gateway endpoint, which disables her
  # Keycloak user (ADR-0144). A raw SQL UPDATE alone would leave her KC login
  # disabled after this chapter exits, breaking acquire_token on the NEXT run.
  st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GW/$SAM_ID/reactivate" >/dev/null 2>&1 || true
  psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE id='$SAM_ID';" >/dev/null 2>&1 || true
  psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE id='$NOOR_ID';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM partners WHERE id='$ORPHAN_ID';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM agents WHERE id='${AGENT_OWNER_AGENT_ID:-00000000-0000-0000-0000-000000000000}';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM partners WHERE id='${AGENT_OWNER_ID:-00000000-0000-0000-0000-000000000000}';" >/dev/null 2>&1 || true
  # Freeze/hide sweep fixtures (T67.12-T67.17).
  psql_exec -c "DELETE FROM network_membership WHERE introducer_partner_id='$KAI_ID' AND member_partner_id='$SAM_ID';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM role_assignments WHERE scope_type='workspace' AND scope_id='${KAI_WS_ID:-00000000-0000-0000-0000-000000000000}' AND partner_id IN ('$SAM_ID','$NOOR_ID') AND role_id=(SELECT id FROM roles WHERE slug='workspace.co_admin' AND collective_id IS NULL);" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id IN (SELECT id FROM projects WHERE slug='$PROJECT_SLUG') AND partner_id IN ('$SAM_ID','$NOOR_ID');" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM projects WHERE slug='$PROJECT_SLUG';" >/dev/null 2>&1 || true
  # Personal-integration fixtures (T67.39-T67.42).
  drop_paused_fixtures
  # Live-token fixtures (T67.36-T67.38).
  drop_window_fixtures
  # Released-handle fixtures (T67.45-T67.49).
  drop_release_fixtures
  # Delivery-route fixtures (T67.33-T67.35), before the carrier they point at.
  drop_route_fixtures
  # Inbound-email fixtures (T67.30-T67.32).
  drop_mail_fixtures
  # Admin-rights fixtures (T67.26-T67.29).
  drop_admin_fixtures
  # Waiting-approval fixtures (T67.23-T67.25).
  drop_approval_fixtures
  # Token fixtures (T67.18-T67.22).
  psql_exec -c "DELETE FROM partner_tokens WHERE partner_id='$SAM_ID' AND name='$TOKEN_NAME';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM schedule_feed_tokens WHERE partner_id='$SAM_ID';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id IN (SELECT id FROM workspaces WHERE slug='sam');" >/dev/null 2>&1 || true
}
GATED_AGENT="e2e-67-gated-agent"
WINDOW_AGENT="e2e-67-window-agent"
WINDOW_STORE="e2e-67-window-store"
PAUSED="e2e-67-paused"
drop_paused_fixtures() {
  local ours="SELECT id FROM integrations WHERE display_name LIKE '$PAUSED%'"
  psql_exec -c "DELETE FROM tickets WHERE title LIKE '$PAUSED%';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM discussion_bindings WHERE partner_integration_id IN ($ours);" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM integrations WHERE display_name LIKE '$PAUSED%';" >/dev/null 2>&1 || true
  if [ -n "${FEED_PID:-}" ]; then kill "$FEED_PID" 2>/dev/null; rm -f "$FEED_LOG"; fi
}
REL_HANDLE_PREFIX="e2e67rel-"
drop_release_fixtures() {
  psql_exec -c "DELETE FROM external_identity_challenges WHERE address LIKE '$REL_HANDLE_PREFIX%';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM external_identities WHERE address LIKE '$REL_HANDLE_PREFIX%';" >/dev/null 2>&1 || true
  [ -n "${REL_BIN_DIR:-}" ] && rm -rf "$REL_BIN_DIR"
}
drop_window_fixtures() {
  psql_exec -c "DELETE FROM agents WHERE name='$WINDOW_AGENT';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM stores WHERE name LIKE '$WINDOW_STORE%';" >/dev/null 2>&1 || true
}
drop_approval_fixtures() {
  psql_exec -c "DROP TRIGGER IF EXISTS e2e_67_fail_stop ON outbox_events; DROP FUNCTION IF EXISTS e2e_67_fail_stop();" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM agents WHERE name='$GATED_AGENT';" >/dev/null 2>&1 || true
}
ANSWER_AGENT="e2e-67-answering-agent"
# Removes only what the section added: sam holds neither grant in the seed.
drop_admin_fixtures() {
  psql_exec -c "DELETE FROM role_assignments WHERE partner_id='$SAM_ID' AND scope_type='collective' AND role_id=(SELECT id FROM roles WHERE slug='collective.admin' AND collective_id IS NULL);" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM platform_model_admins WHERE partner_id='$SAM_ID';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM agents WHERE name='$ANSWER_AGENT';" >/dev/null 2>&1 || true
}
MAIL_AGENT="e2e-67-mail-agent"
MAIL_ADDR="sam-67-offboarding@example.com"
MAIL_INT="e2e-67-greenmail"
drop_mail_fixtures() {
  psql_exec -c "DELETE FROM review_threads WHERE topic='e2e-67 mail';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM questions WHERE agent_id IN (SELECT id FROM agents WHERE name='$MAIL_AGENT');" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM agents WHERE name='$MAIL_AGENT';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM identity_links WHERE address='$MAIL_ADDR';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM external_identities WHERE address='$MAIL_ADDR';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM delivery_routes WHERE address='$MAIL_ADDR';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM inbound_messages WHERE external_id LIKE 'email:e2e-67-%';" >/dev/null 2>&1 || true
  if [ -n "${MAIL_INT_ID:-}" ]; then
    st -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$MAIL_INT_ID" >/dev/null 2>&1 || true
  fi
  # Give the sender role back to whichever integration held it before.
  if [ -n "${PREVIOUS_SENDER_ID:-}" ]; then
    st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$PREVIOUS_SENDER_ID/set-notification-sender" >/dev/null 2>&1 || true
  fi
}
ROUTE_INT="e2e-67-slack"
drop_route_fixtures() {
  # Deleting a route removes its deliveries with it.
  psql_exec -c "DELETE FROM delivery_routes WHERE address LIKE '%-67-route-%';" >/dev/null 2>&1 || true
  psql_exec -c "DELETE FROM integrations WHERE display_name='$ROUTE_INT';" >/dev/null 2>&1 || true
  if [ -n "${SLACK_PID:-}" ]; then kill "$SLACK_PID" 2>/dev/null; rm -f "$SLACK_LOG"; fi
}
TOKEN_NAME="e2e-67-token"
PLUGIN_NAME="e2e-67-plugin"
trap cleanup EXIT

# ---- T67.01 — non-admin gate -----------------------------------------------
step "T67.01" "Non-admin (sam) cannot deactivate noor → 403"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $SAM_TOKEN" "$GW/$NOOR_ID/deactivate")"

# ---- T67.01b — unknown reason is refused before anything changes ------------
step "T67.01b" "An unknown deactivation reason → 400"
assert_eq "400" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason_category":"holiday"}' \
  "$GW/$SAM_ID/deactivate")"

step "T67.01c" "  …sam is not marked deactivated"
assert_eq "t" "$(psql_exec -c "SELECT deactivated_at IS NULL FROM partners WHERE id='$SAM_ID';" | tr -d ' ')"

step "T67.01d" "  …and can still sign in"
assert_nonempty "$(acquire_token sam)"

# ---- T67.02 — admin deactivates sam ----------------------------------------
AUDIT_BEFORE=$(psql_exec -c "SELECT count(*) FROM member_status_changes WHERE target_partner='$SAM_ID' AND action='deactivated';" | tr -d ' ')
step "T67.02" "Admin (kai) deactivates sam → 200"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason_category":"inactivity","reason_note":"E2E test run"}' \
  "$GW/$SAM_ID/deactivate")"

step "T67.02b" "  …deactivated_at is stamped in the DB"
assert_eq "t" "$(psql_exec -c "SELECT deactivated_at IS NOT NULL FROM partners WHERE id='$SAM_ID';" | tr -d ' ')"

step "T67.02c" "  …and the deactivation is audited in member_status_changes"
AUDIT_AFTER=$(psql_exec -c "SELECT count(*) FROM member_status_changes WHERE target_partner='$SAM_ID' AND action='deactivated';" | tr -d ' ')
assert_eq "$((AUDIT_BEFORE + 1))" "$AUDIT_AFTER"

# ---- T67.03 — deactivated member hidden from public list -------------------
step "T67.03" "Deactivated sam hidden from GET /v1/members (non-admin)"
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
assert_eq "hidden" "$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE" \
  | python3 -c "
import json,sys
ms=json.load(sys.stdin)
print('hidden' if not any(m.get('partner_id')=='$SAM_ID' for m in ms) else 'visible')
")"

# ---- T67.04 — admin members list shows deactivated ------------------------
step "T67.04" "Admin GET /v1/admin/members includes sam with deactivated_at set"
assert_eq "ok" "$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/admin/members?collective_id=$COLLECTIVE" \
  | python3 -c "
import json,sys
ms=json.load(sys.stdin)
sam=[m for m in ms if m.get('partner_id')=='$SAM_ID']
print('ok' if sam and sam[0].get('deactivated_at') else 'missing')
")"

# ---- T67.05 — cannot deactivate self ----------------------------------------
step "T67.05" "Admin cannot deactivate themselves → 403"
assert_eq "403" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason_category":"other"}' \
  "$GW/$KAI_ID/deactivate")"

# ---- T67.06 — already deactivated → 409 ------------------------------------
step "T67.06" "Deactivating an already-deactivated member → 409"
assert_eq "409" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason_category":"inactivity"}' \
  "$GW/$SAM_ID/deactivate")"

# ---- T67.07 — reactivate ---------------------------------------------------
step "T67.07" "Admin reactivates sam → 200"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GW/$SAM_ID/reactivate")"

step "T67.07b" "  …deactivated_at is cleared in DB"
assert_eq "t" "$(psql_exec -c "SELECT deactivated_at IS NULL FROM partners WHERE id='$SAM_ID';" | tr -d ' ')"

# ---- T67.08 — reactivated member visible again -----------------------------
step "T67.08" "Reactivated sam visible in GET /v1/members again"
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
assert_eq "visible" "$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE" \
  | python3 -c "
import json,sys
ms=json.load(sys.stdin)
print('visible' if any(m.get('partner_id')=='$SAM_ID' for m in ms) else 'hidden')
")"

# ---- T67.09 — purge blocked by history -------------------------------------
# Stamp noor as deactivated (bypassing KC for E2E speed) to satisfy any
# state pre-condition, then hit the purge endpoint — registry must 409.
psql_exec -c "UPDATE partners SET deactivated_at=now() WHERE id='$NOOR_ID';" >/dev/null 2>&1 || true

step "T67.09" "Cannot purge noor (has history) → 409"
assert_eq "409" "$(st -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GW/$NOOR_ID")"

# Restore noor.
psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE id='$NOOR_ID';" >/dev/null 2>&1 || true

# ---- T67.09b — purge blocked by agent ownership (FK fallback) --------------
# Agents.owner_partner (and similar) reference partners(id) with no ON DELETE
# CASCADE and no dedicated pre-check in PurgeMember — this is the real-world
# case from the bug report (a Partner who owns an agent can't be purged). The
# store must catch the resulting FK violation and map it to the same 409
# history_exists response as the pre-checked tables, not a raw 500.
AGENT_OWNER_WS_ID=$(jpath "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai?collective_id=$COLLECTIVE")" "['workspace_id']")
[ -n "$AGENT_OWNER_WS_ID" ] || { echo "FATAL: could not resolve kai's workspace_id"; exit 1; }

AGENT_OWNER_ID=$(psql_exec -c \
  "INSERT INTO partners (id, collective_id, username, display_name)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), 'e2e-67-agent-owner', 'E2E Agent Owner 67')
   ON CONFLICT (collective_id, username) DO UPDATE SET display_name='E2E Agent Owner 67'
   RETURNING id;" | head -1 | tr -d ' \n')
[ -n "$AGENT_OWNER_ID" ] || { echo "FATAL: could not create agent-owner partner"; exit 1; }

AGENT_OWNER_AGENT_ID=$(psql_exec -c \
  "INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), '$AGENT_OWNER_WS_ID', '$AGENT_OWNER_ID', 'e2e-67-owned-agent', 'assistant', 'test', 'text')
   RETURNING id;" | head -1 | tr -d ' \n')
[ -n "$AGENT_OWNER_AGENT_ID" ] || { echo "FATAL: could not create owned agent"; exit 1; }

step "T67.09b" "Cannot purge a member who owns an agent (FK violation) → 409, not 500"
assert_eq "409" "$(st -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GW/$AGENT_OWNER_ID")"

psql_exec -c "DELETE FROM agents WHERE id='$AGENT_OWNER_AGENT_ID';" >/dev/null 2>&1 || true
psql_exec -c "DELETE FROM partners WHERE id='$AGENT_OWNER_ID';" >/dev/null 2>&1 || true

# ---- T67.10 — purge orphan -------------------------------------------------
step "T67.10" "Purge of never-activated orphan (no history) → 200"
assert_eq "200" "$(st -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GW/$ORPHAN_ID")"

# ---- T67.11 — purged member absent from admin list -------------------------
step "T67.11" "Purged orphan absent from admin members list"
assert_eq "absent" "$(json -H "Authorization: Bearer $KAI_TOKEN" \
  "$REGISTRY_URL/v1/admin/members?collective_id=$COLLECTIVE" \
  | python3 -c "
import json,sys
ms=json.load(sys.stdin)
print('absent' if not any(m.get('partner_id')=='$ORPHAN_ID' for m in ms) else 'present')
")"

# ---- Freeze/hide sweep (ADR-0144) ------------------------------------------
# Every discovery surface must apply the SAME predicate (isDeactivated /
# filterDeactivated in services/registry/offboard_predicate.go): non-admin
# callers get a frozen row stripped, collective:admin sees it badged. The
# network edge list is the one deliberate exception — it's the introducer's
# own relationship roster, never a discovery surface, so it shows the edge
# frozen instead of hiding it.

step "T67.12setup" "  …deactivate sam + build workspace/project/network fixtures"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason_category":"inactivity","reason_note":"freeze/hide sweep"}' \
  "$GW/$SAM_ID/deactivate")"

KAI_WS_ID=$(jpath "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai?collective_id=$COLLECTIVE")" "['workspace_id']")
[ -n "$KAI_WS_ID" ] || { echo "FATAL: could not resolve kai's workspace_id"; exit 1; }

# Add sam (now deactivated) and noor (viewer) as co-admins of kai's workspace —
# sam's role_assignment predates/survives deactivation (ADR-0144: roles are
# never touched), noor's grants her workspace:read without collective:admin.
psql_exec -c "
  INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
  SELECT p.id, (SELECT id FROM roles WHERE slug='workspace.co_admin' AND collective_id IS NULL),
         'workspace', '$KAI_WS_ID', (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), '$KAI_ID'
  FROM partners p WHERE p.id IN ('$SAM_ID','$NOOR_ID')
  ON CONFLICT (partner_id, role_id, scope_type, scope_id) DO NOTHING;" >/dev/null 2>&1

# A durable Associate edge, kai → sam, for the network-edge check.
psql_exec -c "
  INSERT INTO network_membership (collective_id, workspace_id, introducer_partner_id, member_partner_id, tier, status)
  VALUES ((SELECT id FROM collectives WHERE slug='$COLLECTIVE'), '$KAI_WS_ID', '$KAI_ID', '$SAM_ID', 'associate', 'active')
  ON CONFLICT (introducer_partner_id, member_partner_id) DO UPDATE SET status='active';" >/dev/null 2>&1

# A throwaway project with sam + noor as members.
CREATE_PROJ=$(post "$KAI_TOKEN" "$REGISTRY_URL/v1/projects?collective_id=$COLLECTIVE" \
  "{\"slug\":\"$PROJECT_SLUG\",\"display_name\":\"E2E 67 freeze/hide\"}")
assert_eq "ok" "$(jpython "$CREATE_PROJ" "d.get('status','')")"
post "$KAI_TOKEN" "$REGISTRY_URL/v1/projects/$PROJECT_SLUG/members?collective_id=$COLLECTIVE" \
  "{\"username\":\"sam\",\"role_slug\":\"project.member\"}" >/dev/null
post "$KAI_TOKEN" "$REGISTRY_URL/v1/projects/$PROJECT_SLUG/members?collective_id=$COLLECTIVE" \
  "{\"username\":\"noor\",\"role_slug\":\"project.member\"}" >/dev/null

# ---- T67.12/13 — workspace member list -------------------------------------
step "T67.12" "Workspace member list hides deactivated sam from noor (non-admin)"
assert_eq "hidden" "$(jpython "$(get "$NOOR_TOKEN" "$REGISTRY_URL/v1/workspaces/kai/members?collective_id=$COLLECTIVE")" \
  "'hidden' if not any(m.get('partner_id')=='$SAM_ID' for m in d['members']) else 'visible'")"

step "T67.13" "Workspace member list shows deactivated sam, badged, to kai (admin)"
assert_eq "ok" "$(jpython "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai/members?collective_id=$COLLECTIVE")" \
  "'ok' if any(m.get('partner_id')=='$SAM_ID' and m.get('deactivated_at') for m in d['members']) else 'missing'")"

# ---- T67.14/15 — project member list ---------------------------------------
step "T67.14" "Project member list hides deactivated sam from noor (non-admin)"
assert_eq "hidden" "$(jpython "$(get "$NOOR_TOKEN" "$REGISTRY_URL/v1/projects/$PROJECT_SLUG?collective_id=$COLLECTIVE")" \
  "'hidden' if not any(m.get('partner_id')=='$SAM_ID' for m in d['partner_members']) else 'visible'")"

step "T67.15" "Project member list shows deactivated sam, badged, to kai (admin)"
assert_eq "ok" "$(jpython "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/projects/$PROJECT_SLUG?collective_id=$COLLECTIVE")" \
  "'ok' if any(m.get('partner_id')=='$SAM_ID' and m.get('deactivated_at') for m in d['partner_members']) else 'missing'")"

# ---- T67.16 — network edge shown frozen, not hidden ------------------------
step "T67.16" "kai's network edge to deactivated sam stays visible, marked frozen"
# GET /v1/workspaces/{slug}/network is a bare array (ADR-0139), not a {network: [...]} envelope.
assert_eq "ok" "$(jpython "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai/network?collective_id=$COLLECTIVE")" \
  "'ok' if any(n.get('member_partner_id')=='$SAM_ID' and n.get('deactivated_at') for n in d) else 'missing'")"

# ---- T67.17 — the member directory still hides sam (root of profile 404,
# costs picker, and Discover owner filter, which all read this endpoint) ----
step "T67.17" "GET /v1/members still hides deactivated sam"
# GET /v1/members is a bare array (ADR-0139), not a {members: [...]} envelope.
assert_eq "hidden" "$(jpython "$(get "$KAI_TOKEN" "$REGISTRY_URL/v1/members?collective_id=$COLLECTIVE")" \
  "'hidden' if not any(m.get('partner_id')=='$SAM_ID' for m in d) else 'visible'")"

# ---- T67.18-22 — a deactivated member's long-lived tokens (ADR-0144) --------
assert_eq_setup() { [ -n "$1" ] || { echo "FATAL: $2"; exit 1; }; }

step "T67.18setup" "  …reactivate sam, then sam creates a plugin, access token and feed token"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GW/$SAM_ID/reactivate")"
SAM_TOKEN=$(acquire_token sam)

psql_exec -c "DELETE FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id IN (SELECT id FROM workspaces WHERE slug='sam');" >/dev/null 2>&1 || true
PLUGIN_ID=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/plugins?collective_id=$COLLECTIVE" \
  "{\"name\":\"$PLUGIN_NAME\",\"description\":\"offboarding check\"}")" "['id']")
assert_eq_setup "$PLUGIN_ID" "could not create sam's plugin"

PAT_RESP=$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/tokens?collective_id=$COLLECTIVE" \
  "{\"name\":\"$TOKEN_NAME\"}")
PAT=$(jpath "$PAT_RESP" "['token']")
PAT_ID=$(jpath "$PAT_RESP" "['id']")
assert_eq_setup "$PAT" "could not create sam's access token"

# The first create returns the raw feed token; a rotate covers a leftover row.
FEED=$(jpath "$(post "$SAM_TOKEN" "$GATEWAY_URL/v1/schedule/feed-token/rotate" "")" "['token']")
assert_eq_setup "$FEED" "could not create sam's feed token"

GIT_BASE="$REGISTRY_URL/git/$COLLECTIVE/sam/$PLUGIN_ID"
refs_st() { st --max-time 10 -u "sam:$PAT" "$GIT_BASE/info/refs?service=git-upload-pack"; }
zip_st()  { st --max-time 10 -u "sam:$PAT" "$GIT_BASE?format=zip"; }
# A flush packet is enough: the token is checked before the body is read.
pack_st() {
  printf '0000' | st --max-time 10 -X POST -u "sam:$PAT" \
    -H 'Content-Type: application/x-git-upload-pack-request' --data-binary @- "$GIT_BASE/git-upload-pack"
}
feed_st() { st --max-time 5 "$GATEWAY_URL/schedule/feed/$1.ics"; }
last_used() { psql_exec -c "SELECT last_used_at FROM partner_tokens WHERE id='$PAT_ID';"; }

step "T67.18a" "Active member: info/refs → 200"
assert_eq "200" "$(refs_st)"
step "T67.18b" "Active member: git-upload-pack → 200"
assert_eq "200" "$(pack_st)"
step "T67.18c" "Active member: ZIP → 200"
assert_eq "200" "$(zip_st)"
step "T67.18d" "Active member: calendar feed → 200"
assert_eq "200" "$(feed_st "$FEED")"

assert_eq_setup "$(last_used)" "last_used_at was not set by an accepted token"
step "T67.19setup" "  …deactivate sam"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"reason_category":"inactivity","reason_note":"token check"}' \
  "$GW/$SAM_ID/deactivate")"
USED_BEFORE=$(last_used)

step "T67.19a" "Deactivated member: info/refs → 401"
assert_eq "401" "$(refs_st)"
step "T67.19b" "Deactivated member: git-upload-pack → 401"
assert_eq "401" "$(pack_st)"
step "T67.19c" "Deactivated member: ZIP → 401"
assert_eq "401" "$(zip_st)"

step "T67.20" "Deactivated member: calendar feed gives the same 404 as an unknown one"
UNKNOWN=$(curl -s --max-time 5 -w ' %{http_code}' "$GATEWAY_URL/schedule/feed/unknown.ics")
REFUSED=$(curl -s --max-time 5 -w ' %{http_code}' "$GATEWAY_URL/schedule/feed/$FEED.ics")
case "$UNKNOWN" in
  *" 404") if [ "$REFUSED" = "$UNKNOWN" ]; then pass; else fail "status ${REFUSED##* } or body differs from the unknown-token 404"; fi ;;
  *) fail "unknown feed token did not give 404" ;;
esac

step "T67.21" "A refused access token does not update last_used_at"
assert_eq "$USED_BEFORE" "$(last_used)"

step "T67.22setup" "  …reactivate sam"
assert_eq "200" "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GW/$SAM_ID/reactivate")"
step "T67.22a" "Reactivated member: info/refs → 200"
assert_eq "200" "$(refs_st)"
step "T67.22b" "Reactivated member: git-upload-pack → 200"
assert_eq "200" "$(pack_st)"
step "T67.22c" "Reactivated member: ZIP → 200"
assert_eq "200" "$(zip_st)"
step "T67.22d" "Reactivated member: calendar feed → 200"
assert_eq "200" "$(feed_st "$FEED")"


# ---- T67.23-25 — an approval waiting on the member (ADR-0144) ---------------
step "T67.23setup" "  …noor asks sam's agent, which waits for sam's approval"
drop_approval_fixtures
GATED_ID=$(psql_exec -c \
  "INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field, requires_approval)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), (SELECT id FROM workspaces WHERE slug='sam'), '$SAM_ID', '$GATED_AGENT', 'assistant', 'test', 'text', true)
   RETURNING id;" | head -1 | tr -d ' \n')
assert_eq_setup "$GATED_ID" "could not create sam's gated agent"
psql_exec -c "INSERT INTO agent_acls (agent_id, collective_id, subject, level) SELECT id, collective_id, 'open', 'full' FROM agents WHERE id='$GATED_ID';" >/dev/null
PENDING_ID=$(jpath "$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$GATED_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"offboarding check\"}}")" "['interaction_id']")
assert_eq_setup "$PENDING_ID" "noor's interaction was not parked"

# member-marked / approval-status / decided-by
approval_state() {
  psql_exec -c "SELECT p.deactivated_at IS NOT NULL, i.status, COALESCE(i.decided_by::text,'-')
    FROM pending_interactions i JOIN partners p ON p.id = i.owner_partner WHERE i.id='$PENDING_ID';"
}
deactivate_sam() {
  st --max-time 10 -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
    -d '{"reason_category":"inactivity","reason_note":"approval check"}' "$GW/$SAM_ID/deactivate"
}

# Make the last write of the deactivation fail.
psql_exec -c "CREATE FUNCTION e2e_67_fail_stop() RETURNS trigger LANGUAGE plpgsql AS \$\$ BEGIN RAISE EXCEPTION 'e2e-67 induced failure'; END \$\$;
  CREATE TRIGGER e2e_67_fail_stop BEFORE INSERT ON outbox_events FOR EACH ROW
  WHEN (NEW.payload->>'agent_name' = '$GATED_AGENT' AND NEW.payload->>'status' = 'stopped')
  EXECUTE FUNCTION e2e_67_fail_stop();" >/dev/null
step "T67.23" "A deactivation that fails part-way keeps none of its changes"
assert_eq "502 f|pending_approval|-" "$(deactivate_sam) $(approval_state)"
psql_exec -c "DROP TRIGGER e2e_67_fail_stop ON outbox_events; DROP FUNCTION e2e_67_fail_stop();" >/dev/null

step "T67.24" "Trying again → 200; member marked, approval stopped by the admin"
assert_eq "200 t|stopped|$KAI_ID" "$(deactivate_sam) $(approval_state)"

step "T67.25a" "The person who asked is notified"
assert_eq "True" "$(poll_until 20 "True" \
  notif_present "$NOOR_TOKEN" "$GATEWAY_URL/v1/notifications" "$PENDING_ID" "interaction_stopped")"
step "T67.25r" "  …and told that the deactivation is why"
assert_eq "1" "$(psql_count "notifications WHERE subject_id='$PENDING_ID' AND preview='your interaction was stopped because the agent owner was deactivated'")"
step "T67.25b" "  …once, from one stopped interaction"
assert_eq "1 1" "$(psql_count "notifications WHERE subject_id='$PENDING_ID' AND notification_type='interaction_stopped'") \
$(psql_count "interactions WHERE status='stopped' AND response_payload->>'pending_id'='$PENDING_ID'")"

step "T67.25c" "Asking again: told the agent is not taking requests"
REFUSED=$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$GATED_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"asked after\"}}")
assert_eq "not_taking_requests this agent is not taking requests at the moment" \
  "$(jpath "$REFUSED" "['status']") $(jpath "$REFUSED" "['reason']")"
step "T67.25d" "  …and nothing waits on sam"
assert_eq "0" "$(psql_count "pending_interactions WHERE agent_id='$GATED_ID' AND status='pending_approval'")"

# ---- T67.26-29 — a deactivated admin with an unexpired token ----------------
step "T67.26setup" "  …sam is a collective and platform model admin, signs in, is deactivated"
drop_approval_fixtures
drop_admin_fixtures
sam_reactivate() { st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GW/$SAM_ID/reactivate"; }
sam_marked() { psql_exec -c "SELECT deactivated_at IS NOT NULL FROM partners WHERE id='$SAM_ID';" | tr -d ' \n'; }
assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"
psql_exec -c "INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT '$SAM_ID', id, 'collective', c, c FROM roles, (SELECT id AS c FROM collectives WHERE slug='$COLLECTIVE') x
  WHERE slug='collective.admin' AND roles.collective_id IS NULL;" >/dev/null
psql_exec -c "INSERT INTO platform_model_admins (collective_id, partner_id, granted_by)
  SELECT collective_id, id, 'e2e-67' FROM partners WHERE id='$SAM_ID';" >/dev/null
SAM_ADMIN_TOKEN=$(acquire_token sam)
ANSWER_ID=$(psql_exec -c \
  "INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field, runtime_url)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), (SELECT id FROM workspaces WHERE slug='sam'), '$SAM_ID', '$ANSWER_AGENT', 'assistant', 'test', 'answer', '${MOCK_RUNTIME_URL:-http://localhost:7600}')
   RETURNING id;" | head -1 | tr -d ' \n')
assert_eq_setup "$ANSWER_ID" "could not create sam's answering agent"
psql_exec -c "INSERT INTO agent_acls (agent_id, collective_id, subject, level) SELECT id, collective_id, 'open', 'full' FROM agents WHERE id='$ANSWER_ID';" >/dev/null
admin_read()     { st -H "Authorization: Bearer $SAM_ADMIN_TOKEN" "$REGISTRY_URL/v1/admin/members"; }
platform_read()  { st -H "Authorization: Bearer $SAM_ADMIN_TOKEN" "$GATEWAY_URL/v1/platform/model-admins"; }
admin_invite()   { st -X POST -H "Authorization: Bearer $SAM_ADMIN_TOKEN" -H 'Content-Type: application/json' -d '{}' "$REGISTRY_URL/v1/admin/invitations"; }
self_reactivate() { st -X POST -H "Authorization: Bearer $1" "$GW/$2/reactivate"; }
assert_eq_setup "$([ "$(admin_read) $(platform_read)" = "200 200" ] && echo ok)" "sam does not hold the admin rights before deactivation"
assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"

step "T67.26a" "Deactivated admin: list all members → 401"
assert_eq "401" "$(admin_read)"
step "T67.26b" "Deactivated admin: invite a member → 401"
assert_eq "401" "$(admin_invite)"
step "T67.26c" "Deactivated admin: deactivate someone → 401"
assert_eq "401" "$(st -X POST -H "Authorization: Bearer $SAM_ADMIN_TOKEN" -H 'Content-Type: application/json' \
  -d '{"reason_category":"inactivity"}' "$GW/00000000-0000-0000-0000-000000000000/deactivate")"
step "T67.26d" "Deactivated platform model admin → 401"
assert_eq "401" "$(platform_read)"

step "T67.27a" "Deactivated admin cannot reactivate themselves → 401, stays deactivated"
assert_eq "401 t" "$(self_reactivate "$SAM_ADMIN_TOKEN" "$SAM_ID") $(sam_marked)"
step "T67.27b" "An active admin cannot reactivate their own account → 403"
assert_eq "403" "$(self_reactivate "$KAI_TOKEN" "$KAI_ID")"

step "T67.29" "A deactivated member's agent still answers"
ANSWER=$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$ANSWER_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"still there?\"}}")
assert_eq "ok" "$(jpath "$ANSWER" "['status']")"

step "T67.28" "Reactivated by another admin: the same token has its rights again"
assert_eq "200 200 200" "$(sam_reactivate) $(admin_read) $(platform_read)"

# ---- T67.30-32 — email from a deactivated member's address (ADR-0144) -------
step "T67.30setup" "  …sam links an email address and has a review, a question and a discussion to reply to"
drop_admin_fixtures
drop_mail_fixtures
SMTP_HOST="${SMTP_HOST:-localhost}"
SMTP_PORT="${SMTP_PORT:-1025}"
INBOUND_ADDR="noreply@collective.local"
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)
KAI_TOKEN=$(acquire_token kai)

PREVIOUS_SENDER_ID=$(psql_exec -c "SELECT id FROM integrations
  WHERE owner_scope='collective' AND meta->>'is_notification_sender'='true'
    AND collective_id=(SELECT id FROM collectives WHERE slug='$COLLECTIVE');" | tr -d ' \n') \
  || { echo "FATAL: could not read the current notification sender"; exit 1; }
MAIL_INT_ID=$(jpath "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/integrations" \
  "{\"owner_scope\":\"collective\",\"kind\":\"email\",\"display_name\":\"$MAIL_INT\",\"credentials\":{\"smtp_host\":\"$SMTP_HOST\",\"smtp_port\":\"$SMTP_PORT\",\"smtp_security\":\"none\",\"from_address\":\"$INBOUND_ADDR\",\"inbound_mode\":\"imap_poll\",\"imap_host\":\"$SMTP_HOST\",\"imap_port\":\"${GREENMAIL_IMAP_PORT:-3143}\",\"imap_username\":\"$INBOUND_ADDR\",\"imap_password\":\"test\"}}")" "['id']")
assert_eq_setup "$MAIL_INT_ID" "could not create the email integration"
assert_eq_setup "$(st -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$MAIL_INT_ID/set-notification-sender" | grep -x 200)" \
  "could not designate the notification sender"
# The notifier picks the credentials up on its next refresh.
sleep $(( ${CREDS_REFRESH_INTERVAL:-10} + 4 ))

assert_eq_setup "$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/identity-links" \
  "{\"adapter\":\"email\",\"address\":\"$MAIL_ADDR\"}")" "['identity_id']")" "could not link sam's address"
prove_handle sam email "$MAIL_ADDR"

# Sam is emailed at that address while the threads are opened, for the reply
# token each notification carries.
MAIL_ROUTE=$(jpath "$(post "$SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/delivery-routes" \
  "{\"adapter\":\"email\",\"carrier_id\":\"$MAIL_INT_ID\",\"address\":\"$MAIL_ADDR\"}")" "['route_id']")
assert_eq_setup "$MAIL_ROUTE" "could not add sam's email route"

MAIL_AGENT_ID=$(psql_exec -c \
  "INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), (SELECT id FROM workspaces WHERE slug='sam'), '$SAM_ID', '$MAIL_AGENT', 'assistant', 'test', 'text')
   RETURNING id;" | head -1 | tr -d ' \n')
assert_eq_setup "$MAIL_AGENT_ID" "could not create sam's agent"
psql_exec -c "INSERT INTO agent_acls (agent_id, collective_id, subject, level) SELECT id, collective_id, 'open', 'full' FROM agents WHERE id='$MAIL_AGENT_ID';" >/dev/null
MAIL_THREAD=$(jpath "$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$MAIL_AGENT_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"e2e-67 mail\",\"text\":\"opening turn\"}}")" "['thread_id']")
assert_eq_setup "$MAIL_THREAD" "noor could not open a review"
MAIL_QUESTION=$(jpath "$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$MAIL_AGENT_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"e2e-67 mail?\"}}")" "['question_id']")
assert_eq_setup "$MAIL_QUESTION" "noor could not ask a question"
MAIL_DISCUSSION=$(jpath "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/forums/f0000000-0000-0000-0000-000000000001/discussions" \
  '{"topic":"e2e-67 mail","text":"opening message"}')" "['discussion_id']")
assert_eq_setup "$MAIL_DISCUSSION" "kai could not start a discussion"

THREAD_TOKEN=$(reply_token "$MAIL_ADDR" "$MAIL_THREAD")
assert_eq_setup "$THREAD_TOKEN" "sam's review notification carried no reply token"
QUESTION_TOKEN=$(reply_token "$MAIL_ADDR" "$MAIL_QUESTION")
assert_eq_setup "$QUESTION_TOKEN" "sam's question notification carried no reply token"
psql_exec -c "DELETE FROM delivery_routes WHERE id='$MAIL_ROUTE';" >/dev/null

# mail <name> <subject-id> <token> sends a signed reply from sam's address.
mail() {
  send_signed_reply "$MAIL_ADDR" "$INBOUND_ADDR" "e2e-67-$1-$$" "$2" "$3" "reply by email"
}
# inbound <name> waits for the message to be processed and gives its outcome.
# The row is inserted before the outcome is known, so wait for processed_at.
inbound() {
  local where="external_id='email:e2e-67-$1-$$'"
  poll_until 20 "1" psql_count "inbound_messages WHERE $where AND processed_at IS NOT NULL" >/dev/null
  psql_exec -c "SELECT status || ': ' || COALESCE(rejection_reason,'') FROM inbound_messages WHERE $where;"
}
sam_turns()    { psql_count "review_turns WHERE thread_id='$MAIL_THREAD' AND author_partner='$SAM_ID'"; }
sam_messages() { psql_count "discussion_messages WHERE discussion_id='$MAIL_DISCUSSION' AND author_partner='$SAM_ID'"; }
question_state() { psql_exec -c "SELECT status || '/' || COALESCE(answer,'-') FROM questions WHERE id='$MAIL_QUESTION';"; }

assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"
REFUSED="rejected: sender not enrolled: $MAIL_ADDR"
mail review-refused "$MAIL_THREAD" "$THREAD_TOKEN"
mail question-refused "$MAIL_QUESTION" "$QUESTION_TOKEN"
mail discussion-refused "$MAIL_DISCUSSION" ""

step "T67.30a" "Deactivated member: review reply by email is refused"
assert_eq "$REFUSED" "$(inbound review-refused)"
step "T67.30b" "Deactivated member: question answer by email is refused"
assert_eq "$REFUSED" "$(inbound question-refused)"
step "T67.30c" "Deactivated member: discussion reply by email is refused"
assert_eq "$REFUSED" "$(inbound discussion-refused)"
step "T67.31" "The refused replies added nothing"
assert_eq "0 open/- 0" "$(sam_turns) $(question_state) $(sam_messages)"

assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"
mail review-accepted "$MAIL_THREAD" "$THREAD_TOKEN"
mail question-accepted "$MAIL_QUESTION" "$QUESTION_TOKEN"
step "T67.32a" "Reactivated: a review reply from the same address is accepted"
assert_eq "processed: dispatched 1" "$(inbound review-accepted) $(sam_turns)"
step "T67.32b" "Reactivated: a question answer from the same address is accepted"
assert_eq "processed: dispatched answered/reply by email" "$(inbound question-accepted) $(question_state)"

# ---- T67.33-35 — notifications to a deactivated member (ADR-0144) -----------
step "T67.33setup" "  …sam and noor have delivery routes; sam by email and by Slack"
drop_route_fixtures
SAM_ROUTE_ADDR="sam-67-route-$$@example.com"
NOOR_ROUTE_ADDR="noor-67-route-$$@example.com"
SLACK_ROUTE_ADDR="C-67-route-$$"
# A stand-in for Slack's chat.postMessage that records each message it is given.
FAKE_SLACK_PORT="${FAKE_SLACK_PORT_67:-7596}"
SLACK_LOG=$(mktemp)
python3 - "$FAKE_SLACK_PORT" "$SLACK_LOG" <<'PY' &
import sys, http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        self.rfile.read(int(self.headers.get('Content-Length', 0)))
        if self.path.endswith('chat.postMessage'):
            with open(sys.argv[2], 'a') as f: f.write(self.headers.get('Authorization', '') + '\n')
        self.send_response(200); self.send_header('Content-Type', 'application/json'); self.end_headers()
        self.wfile.write(b'{"ok":true,"ts":"1.2"}')
    def log_message(self, *a): pass
http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), H).serve_forever()
PY
SLACK_PID=$!
sleep 0.5

SLACK_INT_ID=$(jpath "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/integrations" \
  "{\"owner_scope\":\"collective\",\"kind\":\"slack\",\"display_name\":\"$ROUTE_INT\",\"credentials\":{\"api_base\":\"http://localhost:$FAKE_SLACK_PORT\",\"bot_token\":\"xoxb-e2e\"}}")" "['id']")
assert_eq_setup "$SLACK_INT_ID" "could not create the Slack carrier"
add_route() { # <token> <username> <adapter> <carrier> <address>
  jpath "$(post "$1" "$REGISTRY_URL/v1/partners/$2/delivery-routes" \
    "{\"adapter\":\"$3\",\"carrier_id\":\"$4\",\"address\":\"$5\"}")" "['route_id']"
}
assert_eq_setup "$(add_route "$SAM_TOKEN" sam email "$MAIL_INT_ID" "$SAM_ROUTE_ADDR")" "could not add sam's email route"
assert_eq_setup "$(add_route "$SAM_TOKEN" sam slack "$SLACK_INT_ID" "$SLACK_ROUTE_ADDR")" "could not add sam's Slack route"
assert_eq_setup "$(add_route "$NOOR_TOKEN" noor email "$MAIL_INT_ID" "$NOOR_ROUTE_ADDR")" "could not add noor's email route"

mailbox() { # <address>: how many messages GreenMail holds for it
  python3 -c "
import imaplib, sys
m = imaplib.IMAP4('$SMTP_HOST', ${GREENMAIL_IMAP_PORT:-3143})
m.login(sys.argv[1], 'test'); m.select('INBOX')
_, ids = m.search(None, 'ALL')
print(len(ids[0].split()))
m.logout()
" "$1" 2>/dev/null || echo 0
}
slack_sent() { wc -l < "$SLACK_LOG" | tr -d ' '; }
# mention <topic>: kai starts a discussion that names sam and noor.
mention() {
  jpath "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/forums/f0000000-0000-0000-0000-000000000001/discussions" \
    "{\"topic\":\"$1\",\"text\":\"@sam @noor $1\"}")" "['discussion_id']"
}
notified() { psql_count "notifications WHERE recipient_id='$1' AND subject_id='$2'"; }
# deliveries <recipient> <subject>: "count status reason" of what was queued.
deliveries() {
  psql_exec -c "SELECT count(*) || ' ' || COALESCE(string_agg(DISTINCT d.status, ','), '-') || ' ' || COALESCE(string_agg(DISTINCT d.last_error, ','), '-')
    FROM channel_deliveries d JOIN notifications n ON n.id = d.notification_id
    WHERE n.recipient_id='$1' AND n.subject_id='$2';"
}
# requeue <recipient> <subject> puts deliveries back to waiting, keeping the time
# they were queued: a delivery that has not been sent yet.
requeue() {
  psql_exec -c "UPDATE channel_deliveries d SET status='pending', last_error=NULL FROM notifications n
    WHERE n.id = d.notification_id AND n.recipient_id='$1' AND n.subject_id='$2';" >/dev/null
}

BEFORE_SUBJECT=$(mention "e2e-67 route before")
assert_eq_setup "$BEFORE_SUBJECT" "kai could not start a discussion"
assert_eq_setup "$([ "$(poll_until 30 "2 ok -" deliveries "$SAM_ID" "$BEFORE_SUBJECT")" = "2 ok -" ] && echo ok)" \
  "sam was not sent to by both routes while active"
GOT="$(poll_until 20 "1" mailbox "$SAM_ROUTE_ADDR") $(slack_sent)"
assert_eq_setup "$([ "$GOT" = "1 1" ] && echo ok)" "sam's mailbox and Slack should hold one message each while active, got: $GOT"

assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"

step "T67.34a" "A delivery still waiting at deactivation is closed with a reason"
requeue "$SAM_ID" "$BEFORE_SUBJECT"
CLOSED="2 permanent_failure not sent: recipient was deactivated"
assert_eq "$CLOSED" "$(poll_until 20 "$CLOSED" deliveries "$SAM_ID" "$BEFORE_SUBJECT")"

MENTION_SUBJECT=$(mention "e2e-67 route during")
QUESTION_SUBJECT=$(jpath "$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
  "{\"agent_id\":\"$MAIL_AGENT_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"e2e-67 route?\"}}")" "['question_id']")
assert_eq_setup "$QUESTION_SUBJECT" "noor could not ask a question"

step "T67.33a" "Deactivated: the notifications are still recorded, for reactivation"
assert_eq "1 1" "$(poll_until 30 "1" notified "$SAM_ID" "$MENTION_SUBJECT") $(poll_until 30 "1" notified "$SAM_ID" "$QUESTION_SUBJECT")"
step "T67.33b" "Another recipient of the same message is still sent theirs"
assert_eq "1 ok - 2" "$(poll_until 30 "1 ok -" deliveries "$NOOR_ID" "$MENTION_SUBJECT") $(poll_until 20 "2" mailbox "$NOOR_ROUTE_ADDR")"
step "T67.33c" "Deactivated: nothing is queued for a mention or for an agent's question"
assert_eq "0 - - 0 - -" "$(deliveries "$SAM_ID" "$MENTION_SUBJECT") $(deliveries "$SAM_ID" "$QUESTION_SUBJECT")"
step "T67.33d" "Deactivated: nothing more reached sam's mailbox or Slack"
assert_eq "1 1" "$(mailbox "$SAM_ROUTE_ADDR") $(slack_sent)"

assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"
step "T67.34b" "Reactivated: a delivery that waited through the deactivation is not sent late"
requeue "$SAM_ID" "$BEFORE_SUBJECT"
assert_eq "$CLOSED 1 1" "$(poll_until 20 "$CLOSED" deliveries "$SAM_ID" "$BEFORE_SUBJECT") $(mailbox "$SAM_ROUTE_ADDR") $(slack_sent)"

step "T67.35" "Reactivated: a new notification reaches sam by email and Slack again"
AFTER_SUBJECT=$(mention "e2e-67 route after")
assert_eq "2 ok - 2 2" "$(poll_until 30 "2 ok -" deliveries "$SAM_ID" "$AFTER_SUBJECT") $(poll_until 20 "2" mailbox "$SAM_ROUTE_ADDR") $(slack_sent)"

# ---- T67.36-38 — a deactivated member's live token, at every service --------
step "T67.36setup" "  …sam signs in; sam has a gated agent, a store and a discussion"
drop_window_fixtures
SAM_OLD_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)
KAI_TOKEN=$(acquire_token kai)
WINDOW_AGENT_ID=$(psql_exec -c \
  "INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field, requires_approval, runtime_url)
   VALUES (gen_random_uuid(), (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), (SELECT id FROM workspaces WHERE slug='sam'), '$SAM_ID', '$WINDOW_AGENT', 'assistant', 'test', 'answer', true, '${MOCK_RUNTIME_URL:-http://localhost:7600}')
   RETURNING id;" | head -1 | tr -d ' \n')
assert_eq_setup "$WINDOW_AGENT_ID" "could not create sam's gated agent"
psql_exec -c "INSERT INTO agent_acls (agent_id, collective_id, subject, level) SELECT id, collective_id, 'open', 'full' FROM agents WHERE id='$WINDOW_AGENT_ID';" >/dev/null
WINDOW_STORE_ID=$(jpath "$(post "$SAM_OLD_TOKEN" "$REGISTRY_URL/v1/workspaces/sam/stores" "{\"name\":\"$WINDOW_STORE\"}")" "['store_id']")
assert_eq_setup "$WINDOW_STORE_ID" "sam could not create a store"
# It names sam: the network edge above leaves sam an associate, who sees only
# discussions they take part in.
WINDOW_DISCUSSION=$(jpath "$(post "$KAI_TOKEN" "$GATEWAY_URL/v1/forums/f0000000-0000-0000-0000-000000000001/discussions" \
  '{"topic":"e2e-67 window","text":"@sam opening message"}')" "['discussion_id']")
assert_eq_setup "$WINDOW_DISCUSSION" "kai could not start a discussion"

# park: noor asks sam's gated agent; gives the pending approval's id.
park() {
  jpath "$(post "$NOOR_TOKEN" "$GATEWAY_URL/v1/interactions" \
    "{\"agent_id\":\"$WINDOW_AGENT_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"message\":\"window check\"}}")" "['interaction_id']"
}
pending_status() { psql_exec -c "SELECT status FROM pending_interactions WHERE id='$1';" | tr -d ' \n'; }
# Each of these gives the HTTP status sam's old token gets.
old()          { st --max-time 10 -H "Authorization: Bearer $SAM_OLD_TOKEN" "$@"; }
approve()      { old -X POST "$GATEWAY_URL/v1/interactions/$1/approve"; }
rename_store() { old -X PATCH -H 'Content-Type: application/json' -d "{\"name\":\"$1\"}" "$REGISTRY_URL/v1/stores/$WINDOW_STORE_ID"; }
store_name()   { psql_exec -c "SELECT name FROM stores WHERE id='$WINDOW_STORE_ID';" | tr -d ' \n'; }
read_thread()  { old "$GATEWAY_URL/v1/discussions/$WINDOW_DISCUSSION"; }
post_thread()  { old -X POST -H 'Content-Type: application/json' -d '{"text":"from sam"}' "$GATEWAY_URL/v1/discussions/$WINDOW_DISCUSSION/messages"; }
thread_posts() { psql_count "discussion_messages WHERE discussion_id='$WINDOW_DISCUSSION' AND author_partner='$SAM_ID'"; }
read_usage()   { old "$METER_URL/v1/usage"; }
chat()         { old -X POST -H 'Content-Type: application/json' -d '{"messages":[{"role":"user","content":"hello"}]}' "$CONCIERGE_URL/v1/concierge/chat"; }

FIRST_PENDING=$(park)
assert_eq_setup "$FIRST_PENDING" "noor's interaction was not parked"
step "T67.36a" "Before deactivation: approve a request on own agent → 200"
assert_eq "200" "$(approve "$FIRST_PENDING")"
step "T67.36b" "Before deactivation: change own store → 200"
assert_eq "200" "$(rename_store "$WINDOW_STORE-before")"
step "T67.36c" "Before deactivation: read a discussion → 200, post to it → 200"
assert_eq "200 200 1" "$(read_thread) $(post_thread) $(thread_posts)"
step "T67.36d" "Before deactivation: read usage → 200"
assert_eq "200" "$(read_usage)"

assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"
# A request waiting on a deactivated owner: the gateway queues none and the
# deactivation stops the earlier ones, so it is a copy of the first made here.
SECOND_PENDING=$(psql_exec -c \
  "INSERT INTO pending_interactions (collective_id, agent_id, agent_name, caller_partner, owner_partner, engagement_level, request_payload, agent_snapshot)
   SELECT collective_id, agent_id, agent_name, caller_partner, owner_partner, engagement_level, request_payload, agent_snapshot
   FROM pending_interactions WHERE id='$FIRST_PENDING'
   RETURNING id;" | head -1 | tr -d ' \n')
assert_eq_setup "$SECOND_PENDING" "could not queue a second request"

step "T67.37a" "Deactivated: approve → 401, the request still waits"
assert_eq "401 pending_approval" "$(approve "$SECOND_PENDING") $(pending_status "$SECOND_PENDING")"
step "T67.37b" "Deactivated: change own store → 401, name unchanged"
assert_eq "401 $WINDOW_STORE-before" "$(rename_store "$WINDOW_STORE-after") $(store_name)"
step "T67.37c" "Deactivated: read a discussion → 401, post → 401, nothing added"
assert_eq "401 401 1" "$(read_thread) $(post_thread) $(thread_posts)"
step "T67.37d" "Deactivated: read usage → 401"
assert_eq "401" "$(read_usage)"
step "T67.37e" "Deactivated: concierge chat → 401"
assert_eq "401" "$(chat)"

assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"
step "T67.38a" "Reactivated: the same token approves the request"
assert_eq "200" "$(approve "$SECOND_PENDING")"
step "T67.38b" "Reactivated: the same token changes the store"
assert_eq "200 $WINDOW_STORE-after" "$(rename_store "$WINDOW_STORE-after") $(store_name)"
step "T67.38c" "Reactivated: the same token reads and posts"
assert_eq "200 200 2" "$(read_thread) $(post_thread) $(thread_posts)"
step "T67.38d" "Reactivated: the same token reads usage"
assert_eq "200" "$(read_usage)"

# ---- T67.39-42 — a deactivated member's personal integrations (ADR-0144) ----
step "T67.39setup" "  …sam connects GitHub, Slack and a calendar; kai connects the collective's"
drop_paused_fixtures
FEED_PORT="${FAKE_FEED_PORT_67:-7597}"
FEED_LOG=$(mktemp)
# A stand-in calendar feed that records each fetch.
python3 - "$FEED_PORT" "$FEED_LOG" <<'PY' &
import sys, http.server
class H(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        with open(sys.argv[2], 'a') as f: f.write('fetched\n')
        self.send_response(200); self.send_header('Content-Type', 'text/calendar'); self.end_headers()
        self.wfile.write(b'BEGIN:VCALENDAR\r\nVERSION:2.0\r\nEND:VCALENDAR\r\n')
    def log_message(self, *a): pass
http.server.HTTPServer(('127.0.0.1', int(sys.argv[1])), H).serve_forever()
PY
FEED_PID=$!
sleep 0.5

# The network edge above leaves sam an associate, who cannot bind a forum.
psql_exec -c "DELETE FROM network_membership WHERE introducer_partner_id='$KAI_ID' AND member_partner_id='$SAM_ID';" >/dev/null
SAM_TOKEN=$(acquire_token sam)
SAM_WS_ID=$(jpath "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/sam")" "['workspace_id']")
OWN_SECRET="e2e-67-own-$$"
SHARED_SECRET="e2e-67-shared-$$"
OWN_BOT="xoxb-67-own-$$"
SHARED_BOT="xoxb-67-shared-$$"
# integration <token> <scope> <name> <kind> <spine> <credentials json>
integration() {
  local ws=""
  [ "$2" = "partner" ] && ws="\"workspace_id\":\"$SAM_WS_ID\","
  jpath "$(post "$1" "$GATEWAY_URL/v1/integrations" \
    "{\"owner_scope\":\"$2\",$ws\"kind\":\"$4\",\"enabled_spines\":[\"$5\"],\"display_name\":\"$PAUSED $3\",\"credentials\":$6}")" "['id']"
}
slack_creds() { echo "{\"api_base\":\"http://localhost:$FAKE_SLACK_PORT\",\"bot_token\":\"$1\"}"; }
OWN_GH=$(integration "$SAM_TOKEN" partner "own github $$" github tasks "{\"token\":\"ghp_e2e\",\"webhook_secret\":\"$OWN_SECRET\"}")
SHARED_GH=$(integration "$KAI_TOKEN" collective "shared github $$" github tasks "{\"token\":\"ghp_e2e\",\"webhook_secret\":\"$SHARED_SECRET\"}")
OWN_SLACK=$(integration "$SAM_TOKEN" partner "own slack $$" slack discuss "$(slack_creds "$OWN_BOT")")
SHARED_SLACK=$(integration "$KAI_TOKEN" collective "shared slack $$" slack discuss "$(slack_creds "$SHARED_BOT")")
OWN_CAL=$(integration "$SAM_TOKEN" partner "own calendar $$" ical schedule "{\"feed_url\":\"http://127.0.0.1:$FEED_PORT/feed.ics\"}")
for id in "$OWN_GH" "$SHARED_GH" "$OWN_SLACK" "$SHARED_SLACK" "$OWN_CAL"; do
  assert_eq_setup "$id" "could not create an integration"
done

# bound_ticket <name> <issue> <integration-id>: a ticket synced with a GitHub issue.
bound_ticket() {
  local tid
  tid=$(psql_exec -c "SELECT gen_random_uuid();" | tr -d ' \n')
  psql_exec -c "INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id)
    VALUES ('$tid', (SELECT id FROM collectives WHERE slug='$COLLECTIVE'), '$PAUSED $1', 'b', '$KAI_ID', gen_random_uuid());" >/dev/null
  psql_exec -c "INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
    VALUES ((SELECT id FROM collectives WHERE slug='$COLLECTIVE'), '$tid', 'github-issues', 'e2e67/repo$$/$2', '$3');" >/dev/null
  echo "$tid"
}
OWN_TICKET=$(bound_ticket own 1 "$OWN_GH")
SHARED_TICKET=$(bound_ticket shared 2 "$SHARED_GH")
# webhook <secret> <issue> <comment-id> [login [text]]: a signed GitHub comment;
# gives the status.
webhook() {
  local body sig
  local login="${4:-e2e67}"
  body="{\"action\":\"created\",\"repository\":{\"full_name\":\"e2e67/repo$$\"},\"issue\":{\"number\":$2,\"title\":\"t\",\"state\":\"open\"},\"comment\":{\"id\":$3,\"body\":\"${5:-from github}\",\"user\":{\"login\":\"$login\"}},\"sender\":{\"login\":\"$login\"}}"
  sig="sha256=$(printf '%s' "$body" | openssl dgst -sha256 -hmac "$1" -hex | sed 's/^.* //')"
  st --max-time 10 -X POST -H "X-Hub-Signature-256: $sig" -H "X-GitHub-Event: issue_comment" \
    -H "X-GitHub-Delivery: e2e-67-$3-$$" -H 'Content-Type: application/json' \
    -d "$body" "$GATEWAY_URL/v1/inbound/github-issues/events?collective_id=$COLLECTIVE"
}
comments() { psql_count "ticket_comments WHERE ticket_id='$1' AND deleted_at IS NULL"; }

# bound_forum <token> <slug> <integration-id>: a forum mirrored to Slack.
bound_forum() {
  local fid
  fid=$(jpath "$(post "$1" "$REGISTRY_URL/v1/forums" "{\"slug\":\"$2\",\"name\":\"$2\"}")" "['forum_id']")
  [ -n "$fid" ] || return 1
  post "$1" "$GATEWAY_URL/v1/forums/$fid/bindings" \
    "{\"adapter_type\":\"slack\",\"external_ref\":\"C-$2\",\"partner_integration_id\":\"$3\"}" >/dev/null
  echo "$fid"
}
OWN_FORUM=$(bound_forum "$SAM_TOKEN" "e2e-67-own-$$" "$OWN_SLACK")
SHARED_FORUM=$(bound_forum "$KAI_TOKEN" "e2e-67-shared-$$" "$SHARED_SLACK")
assert_eq_setup "$OWN_FORUM" "sam could not create a forum"
assert_eq_setup "$SHARED_FORUM" "kai could not create a forum"
# say <forum-id>: kai starts a discussion there.
say() { post "$KAI_TOKEN" "$GATEWAY_URL/v1/forums/$1/discussions" '{"topic":"e2e-67 paused","text":"hello"}' >/dev/null; }
sent_by() { grep -c "Bearer $1\$" "$SLACK_LOG" | tr -d ' '; }
fetches() { wc -l < "$FEED_LOG" | tr -d ' '; }
# more_fetches <count>: yes once the feed has been fetched more often than that.
more_fetches() { [ "$(fetches)" -gt "$1" ] && echo yes || echo no; }

step "T67.39a" "Before deactivation: sam's GitHub webhook adds a comment"
assert_eq "200 1" "$(webhook "$OWN_SECRET" 1 6701) $(comments "$OWN_TICKET")"
step "T67.39b" "Before deactivation: a message leaves through sam's Slack connection"
say "$OWN_FORUM"
assert_eq "1" "$(poll_until 20 "1" sent_by "$OWN_BOT")"
step "T67.39c" "Before deactivation: sam's calendar is fetched"
assert_eq "yes" "$(poll_until 30 "yes" more_fetches 0)"

assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"
# A poll that began before the deactivation may still be running.
sleep 3
FETCHED=$(fetches)

step "T67.40a" "Deactivated: a correctly signed webhook is refused and writes nothing"
assert_eq "401 1" "$(webhook "$OWN_SECRET" 1 6702) $(comments "$OWN_TICKET")"
step "T67.41a" "Deactivated: the collective's webhook still adds a comment"
assert_eq "200 1" "$(webhook "$SHARED_SECRET" 2 6703) $(comments "$SHARED_TICKET")"
say "$OWN_FORUM"
say "$SHARED_FORUM"
step "T67.41b" "Deactivated: a message still leaves through the collective's connection"
assert_eq "1" "$(poll_until 20 "1" sent_by "$SHARED_BOT")"
step "T67.40b" "Deactivated: nothing more leaves through sam's"
sleep 2
assert_eq "1" "$(sent_by "$OWN_BOT")"
step "T67.40c" "Deactivated: sam's calendar is not fetched over two poll intervals"
sleep 5
assert_eq "$FETCHED" "$(fetches)"

# paused <path> <integration-id>: the list's paused flag for that integration.
paused() {
  get "$KAI_TOKEN" "$GATEWAY_URL/v1/$1/bindings" |
    python3 -c 'import sys,json; print(next((b["paused"] for b in json.load(sys.stdin)["bindings"] if b.get("partner_integration_id") == sys.argv[1]), "none"))' "$2"
}
step "T67.43a" "Deactivated: sam's forum and ticket connections are listed as paused"
assert_eq "True True False False" \
  "$(paused "forums/$OWN_FORUM" "$OWN_SLACK") $(paused "tickets/$OWN_TICKET" "$OWN_GH") $(paused "forums/$SHARED_FORUM" "$SHARED_SLACK") $(paused "tickets/$SHARED_TICKET" "$SHARED_GH")"

assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"
step "T67.43b" "Reactivated: they are no longer paused"
assert_eq "False False" "$(paused "forums/$OWN_FORUM" "$OWN_SLACK") $(paused "tickets/$OWN_TICKET" "$OWN_GH")"
step "T67.42a" "Reactivated: sam's GitHub webhook adds a comment again"
assert_eq "200 2" "$(webhook "$OWN_SECRET" 1 6704) $(comments "$OWN_TICKET")"
step "T67.42b" "Reactivated: a message leaves through sam's connection again"
say "$OWN_FORUM"
assert_eq "2" "$(poll_until 20 "2" sent_by "$OWN_BOT")"
step "T67.42c" "Reactivated: sam's calendar is fetched again"
assert_eq "yes" "$(poll_until 30 "yes" more_fetches "$FETCHED")"

assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"
step "T67.44a" "An admin replaces sam's paused forum connection with the collective's"
post "$KAI_TOKEN" "$GATEWAY_URL/v1/forums/$OWN_FORUM/bindings" \
  "{\"adapter_type\":\"slack\",\"external_ref\":\"C-replaced-$$\",\"partner_integration_id\":\"$SHARED_SLACK\"}" >/dev/null
assert_eq "False none" "$(paused "forums/$OWN_FORUM" "$SHARED_SLACK") $(paused "forums/$OWN_FORUM" "$OWN_SLACK")"
step "T67.44b" "…and the next new discussion reaches Slack through it"
BEFORE=$(sent_by "$SHARED_BOT")
say "$OWN_FORUM"
assert_eq "$((BEFORE + 1))" "$(poll_until 20 "$((BEFORE + 1))" sent_by "$SHARED_BOT")"
assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"

# ---- T67.45-49 — a collective admin releases a leaver's handle ---------------
step "T67.45setup" "  …sam proves a GitHub handle on the collective's integration"
REL_HANDLE="$REL_HANDLE_PREFIX$$"
REL_URL="$REGISTRY_URL/v1/admin/external-identities"
SAM_TOKEN=$(acquire_token sam)
NOOR_TOKEN=$(acquire_token noor)
# link <token> <user>: the user's link to the handle; gives its id.
link() {
  jpath "$(post "$1" "$REGISTRY_URL/v1/partners/$2/identity-links" \
    "{\"adapter\":\"github\",\"address\":\"$REL_HANDLE\",\"integration_id\":\"$SHARED_GH\"}")" "['identity_id']"
}
# prove <token> <identity-id> <comment-id>: proves the link as a member would, by
# posting the line given out from the handle; gives the state the link is left in.
prove() {
  local line
  line=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $1" "$GATEWAY_URL/v1/identity-links/$2/proof")" "['line']")
  [ -n "$line" ] || { echo "no line"; return; }
  webhook "$SHARED_SECRET" 2 "$3" "$REL_HANDLE" "$line" >/dev/null
  get "$1" "$REGISTRY_URL/v1/partners/$(decode_jwt "$1" | python3 -c 'import sys,json;print(json.load(sys.stdin)["preferred_username"])')/identity-links" |
    python3 -c 'import sys,json;print(next((l["state"] for l in json.load(sys.stdin)["identities"] if l["identity_id"]==sys.argv[1]), "gone"))' "$2"
}
# Each member may start five proofs an hour, so clear those of an earlier run.
psql_exec -c "DELETE FROM external_identity_challenges WHERE address LIKE '$REL_HANDLE_PREFIX%';" >/dev/null 2>&1 || true
# credited <text>: who the shared ticket's comment with that text reads as.
credited() {
  get "$KAI_TOKEN" "$GATEWAY_URL/v1/tickets/$SHARED_TICKET" |
    python3 -c 'import sys,json
rows=json.load(sys.stdin)["comments"]
print(next((c.get("author_username") or c.get("author_external","") for c in rows if c.get("body")==sys.argv[1]), "none"))' "$1"
}
assert_eq_setup "$(webhook "$SHARED_SECRET" 2 6750 "$REL_HANDLE" "before the link" | grep -x 200)" "the webhook was refused"
SAM_LINK=$(link "$SAM_TOKEN" sam)
assert_eq_setup "$(prove "$SAM_TOKEN" "$SAM_LINK" 6760 | grep -x proven)" "could not prove sam's handle"
assert_eq_setup "$(webhook "$SHARED_SECRET" 2 6751 "$REL_HANDLE" "while proven" | grep -x 200)" "the webhook was refused"
release() { st -X POST -H "Authorization: Bearer $1" "$REL_URL/$SAM_LINK/release"; }

step "T67.45a" "A non-admin can neither list nor release (403)"
assert_eq "403 403" "$(st -H "Authorization: Bearer $NOOR_TOKEN" "$REL_URL") $(release "$NOOR_TOKEN")"
step "T67.45b" "While sam is active the release is refused (409)"
assert_eq "409" "$(release "$KAI_TOKEN")"

assert_eq_setup "$(deactivate_sam | grep -x 200)" "could not deactivate sam"
NOOR_LINK=$(link "$NOOR_TOKEN" noor)
assert_eq_setup "$NOOR_LINK" "noor could not link the handle"
step "T67.46a" "Deactivated: the handle is listed as held by sam"
assert_eq "sam" "$(jpython "$(get "$KAI_TOKEN" "$REL_URL")" "next((h['username'] for h in d['held'] if h['identity_id']=='$SAM_LINK'), '')")"
step "T67.46b" "…and noor's proof is held, not granted"
assert_eq "held" "$(prove "$NOOR_TOKEN" "$NOOR_LINK" 6761)"

record() {
  psql_exec -c "SELECT end_reason || ' ' || ended_by || ' ' || (ended_at IS NOT NULL) || ' ' || extract(epoch FROM ended_at) FROM external_identities WHERE id='$SAM_LINK';" | sed 's/^ *//' | head -1
}
step "T67.47a" "kai releases it: the record names the reason, the admin and the time"
assert_eq "200 released $KAI_ID true" "$(release "$KAI_TOKEN") $(record | cut -d' ' -f1-3)"
RECORD=$(record)
step "T67.47b" "Releasing again changes nothing"
assert_eq "200 $RECORD" "$(release "$KAI_TOKEN") $(record)"
step "T67.47c" "The CLI lists it under past releases and no longer as held"
REL_BIN_DIR=$(mktemp -d)
(cd "$HERE/../../clients/cli" && go build -o "$REL_BIN_DIR/collective" .)
cli_kai() {
  COLLECTIVE_CONFIG_DIR="$REL_BIN_DIR/kai" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" CLIENT_ID="$CLIENT_ID" \
    REGISTRY_URL="$REGISTRY_URL" "$REL_BIN_DIR/collective" "$@"
}
cli_kai login -user kai -password dev >/dev/null 2>&1
OUT=$(cli_kai member handles)
assert_eq "1 0" "$(grep -c "github $REL_HANDLE  held by sam, released by kai" <<<"$OUT") $(grep -c "  - $SAM_LINK" <<<"$OUT")"

step "T67.48a" "noor proves the handle and a new comment from it is noor's"
assert_eq "proven 200 noor" \
  "$(prove "$NOOR_TOKEN" "$NOOR_LINK" 6762) $(webhook "$SHARED_SECRET" 2 6752 "$REL_HANDLE" "after the release") $(credited "after the release")"
step "T67.48b" "The earlier comments stay sam's"
assert_eq "sam sam" "$(credited "before the link") $(credited "while proven")"

assert_eq_setup "$(sam_reactivate | grep -x 200)" "could not reactivate sam"
SAM_TOKEN=$(acquire_token sam)
step "T67.49" "Reactivated: sam's link to the handle shows not proven"
assert_eq "not_proven" "$(jpython "$(get "$SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/identity-links")" \
  "' '.join(l['state'] for l in d['identities'] if l['address']=='$REL_HANDLE')")"

print_summary
