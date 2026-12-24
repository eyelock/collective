#!/usr/bin/env bash
# 44 — Tasks as a first-class, gateway-owned item (ADR-0072 — unify tasks & tickets).
#
# Under ADR-0072 the Tasks domain is a single gateway item (the `tickets` table).
# A task can stand alone (quick-capture, no project) or live inside a project,
# moves through a draft→ticket lifecycle, and carries at most one assignee
# (partner XOR agent). This walks the new gateway surface end-to-end:
#
#   1. Standalone quick-capture           POST /v1/tickets (no project_id) → draft, no project
#   2. Draft listable as standalone       GET  /v1/tickets?project_id=none&lifecycle=draft
#   3. Promote draft → committed ticket    POST /v1/tickets/{id}/promote
#   4. Assignment (agent XOR partner)      assignee_agent / assignee_partner filters; both-set → 400
#   5. Move into / out of a project        PATCH project_id; ?project_id=<uuid> vs =none
#   6. Status vocab                        PATCH todo→in_progress→blocked→done; invalid → 400
#   7. Authorization (ADR-0087)           the anchor decides the gate: project tasks
#                                          invisible to non-members (silent 404 + list
#                                          filtering); review parties may spawn/work
#                                          source tasks, strangers may not
#
# Run by Kai against the default collective (c0), with Noor as the non-member
# and Sam as the review party. Assignees use seeded same-collective ids so the
# composite (collective_id, assignee_*) FKs are satisfied.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 44 — Tasks first-class (ADR-0072)  ==================="

KAI_ID="00000000-0000-0000-0000-000000000001"     # Kai (partner)
NOOR_ID="00000000-0000-0000-0000-000000000002"    # Noor (partner, same collective c0)
PSLUG="e2e-tasks-fc"

KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)
SAM_TOKEN=$(acquire_token sam)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

step "T44.0" "Kai acquires a token"
assert_nonempty "$KAI_TOKEN"

# Deterministic re-runs: clear any tickets this script created (matched by the
# titles it uses) plus the helper project + review thread it stands up.
TITLES="'Quick capture: call the caterer','Assigned to the joke agent','Assigned to Noor','Roaming task','Status walk','Project-gated task','Review follow-up'"
psql_exec -c "DELETE FROM ticket_comments WHERE ticket_id IN (SELECT id FROM tickets WHERE title IN ($TITLES));" >/dev/null 2>&1
psql_exec -c "DELETE FROM tickets WHERE title IN ($TITLES);" >/dev/null 2>&1
psql_exec -c "
  DELETE FROM notifications WHERE subject_id IN (SELECT id FROM review_threads WHERE topic='T44 authz review');
  DELETE FROM review_turns WHERE thread_id IN (SELECT id FROM review_threads WHERE topic='T44 authz review');
  DELETE FROM review_threads WHERE topic='T44 authz review';" >/dev/null 2>&1
psql_exec -c "DELETE FROM tickets WHERE project_id IN (SELECT id FROM projects WHERE slug='$PSLUG');" >/dev/null 2>&1
psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id IN (SELECT id FROM projects WHERE slug='$PSLUG');" >/dev/null 2>&1
psql_exec -c "DELETE FROM projects WHERE slug='$PSLUG';" >/dev/null 2>&1

# === 1. Standalone quick-capture ===========================================
step "T44.1" "Quick-capture a standalone task — no project_id → 200"
QC=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"title":"Quick capture: call the caterer","body":"confirm the lunch order"}' \
  "$GATEWAY_URL/v1/tickets")
assert_eq "ok" "$(jpath "$QC" "['status']")"
QC_ID=$(jpath "$QC" "['ticket_id']")

step "T44.2" "  …the new task is a draft with no project"
QCROW=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets/$QC_ID")
ISDRAFT=$(jpython "$QCROW" "d['lifecycle']=='draft' and not d.get('project_id') and not d.get('project_name')")
assert_eq "True" "$ISDRAFT"

# === 2. Draft is listable as standalone ====================================
step "T44.3" "GET /v1/tickets?project_id=none&lifecycle=draft includes the quick-capture"
SL=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?project_id=none&lifecycle=draft")
HAS=$(jpython "$SL" "any(t['ticket_id']==\"$QC_ID\" for t in d)")
assert_eq "True" "$HAS"

# === 3. Promote draft → committed ticket ===================================
step "T44.4" "Promote the draft → lifecycle=ticket"
PROM=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets/$QC_ID/promote")
assert_eq "ticket" "$(jpath "$PROM" "['lifecycle']")"

step "T44.5" "  …it now appears under ?lifecycle=ticket"
TL=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?lifecycle=ticket")
HAS=$(jpython "$TL" "any(t['ticket_id']==\"$QC_ID\" for t in d)")
assert_eq "True" "$HAS"

step "T44.6" "  …and is no longer in ?lifecycle=draft"
DL=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?lifecycle=draft")
GONE=$(jpython "$DL" "not any(t['ticket_id']==\"$QC_ID\" for t in d)")
assert_eq "True" "$GONE"

# === 4. Assignment (agent XOR partner) =====================================
step "T44.7" "Create a task assigned to an agent"
TA=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"title\":\"Assigned to the joke agent\",\"body\":\"make it funny\",\"assignee_agent\":\"$JOKE_ID\"}" \
  "$GATEWAY_URL/v1/tickets")
TA_ID=$(jpath "$TA" "['ticket_id']")
assert_nonempty "$TA_ID"

step "T44.8" "Create a task assigned to a partner"
TP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"title\":\"Assigned to Noor\",\"body\":\"review the floor plan\",\"assignee_partner\":\"$NOOR_ID\"}" \
  "$GATEWAY_URL/v1/tickets")
TP_ID=$(jpath "$TP" "['ticket_id']")
assert_nonempty "$TP_ID"

step "T44.9" "?assignee_agent=<id> returns the agent task and not the partner task"
AG=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?assignee_agent=$JOKE_ID")
OK=$(jpython "$AG" "any(t['ticket_id']==\"$TA_ID\" for t in d) and not any(t['ticket_id']==\"$TP_ID\" for t in d)")
assert_eq "True" "$OK"

step "T44.10" "?assignee_partner=<id> returns the partner task and not the agent task"
PA=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?assignee_partner=$NOOR_ID")
OK=$(jpython "$PA" "any(t['ticket_id']==\"$TP_ID\" for t in d) and not any(t['ticket_id']==\"$TA_ID\" for t in d)")
assert_eq "True" "$OK"

step "T44.11" "Creating a task with BOTH assignees set is rejected (400, tickets_one_assignee)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"title\":\"both\",\"body\":\"x\",\"assignee_partner\":\"$NOOR_ID\",\"assignee_agent\":\"$JOKE_ID\"}" \
  "$GATEWAY_URL/v1/tickets")
assert_eq "400" "$STATUS"

# === 5. Move into / out of a project =======================================
step "T44.12" "Stand up a project to attach a task to"
CREATE=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"slug\":\"$PSLUG\",\"display_name\":\"E2E Tasks FC\",\"description\":\"task home\"}" \
  "$REGISTRY_URL/v1/projects")
PID=$(jpath "$CREATE" "['project_id']")
assert_nonempty "$PID"

step "T44.13" "Create a roaming standalone task"
RT=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"title":"Roaming task","body":"moves around"}' \
  "$GATEWAY_URL/v1/tickets")
RT_ID=$(jpath "$RT" "['ticket_id']")
assert_nonempty "$RT_ID"

step "T44.14" "PATCH project_id attaches it → appears under ?project_id=<uuid>"
curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"project_id\":\"$PID\"}" "$GATEWAY_URL/v1/tickets/$RT_ID" >/dev/null
IN=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?project_id=$PID")
HAS=$(jpython "$IN" "any(t['ticket_id']==\"$RT_ID\" and t.get('project_id')==\"$PID\" for t in d)")
assert_eq "True" "$HAS"

step "T44.15" "PATCH project_id to empty detaches it → appears under ?project_id=none"
curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"project_id":""}' "$GATEWAY_URL/v1/tickets/$RT_ID" >/dev/null
OUT=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?project_id=none")
HAS=$(jpython "$OUT" "any(t['ticket_id']==\"$RT_ID\" for t in d)")
STILL=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets?project_id=$PID")
NOTIN=$(jpython "$STILL" "not any(t['ticket_id']==\"$RT_ID\" for t in d)")
if [ "$HAS" = "True" ] && [ "$NOTIN" = "True" ]; then pass; else fail "detach mismatch (none=$HAS, project-excludes=$NOTIN)"; fi

# === 6. Status vocab =======================================================
step "T44.16" "Create a task and walk todo→in_progress→blocked→done"
SW=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"title":"Status walk","body":"walk the vocab"}' \
  "$GATEWAY_URL/v1/tickets")
SW_ID=$(jpath "$SW" "['ticket_id']")
WALK_OK="True"
for s in todo in_progress blocked done; do
  R=$(curl -s -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
    -d "{\"status\":\"$s\"}" "$GATEWAY_URL/v1/tickets/$SW_ID")
  [ "$(jpath "$R" "['status']" 2>/dev/null)" = "ok" ] || WALK_OK="False"
done
assert_eq "True" "$WALK_OK"

step "T44.17" "  …the final state is done (GET reflects the last transition)"
FINAL=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets/$SW_ID")
assert_eq "done" "$(jpath "$FINAL" "['status']")"

step "T44.18" "An invalid status (open — old vocab) is rejected (400)"
STATUS=$(http_status -X PATCH -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"status":"open"}' "$GATEWAY_URL/v1/tickets/$SW_ID")
assert_eq "400" "$STATUS"

# === 7. Authorization — the anchor decides the gate (ADR-0087) =============
step "T44.19" "Kai files a task inside his project (he is project.owner)"
PT=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"project_id\":\"$PID\",\"title\":\"Project-gated task\",\"body\":\"members only\"}" \
  "$GATEWAY_URL/v1/tickets")
PT_ID=$(jpath "$PT" "['ticket_id']")
assert_nonempty "$PT_ID"

step "T44.20" "Noor (no role on the project) gets a silent 404 on GET — never a 403 that confirms it exists"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/tickets/$PT_ID")
assert_eq "404" "$STATUS"

step "T44.21" "  …and cannot mutate it either (PATCH → 404)"
STATUS=$(http_status -X PATCH -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d '{"status":"done"}' "$GATEWAY_URL/v1/tickets/$PT_ID")
assert_eq "404" "$STATUS"

step "T44.22" "List filtering: Noor's task list excludes the project task; Kai's includes it"
NL=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/tickets")
KL=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets")
NOOR_BLIND=$(jpython "$NL" "not any(t['ticket_id']==\"$PT_ID\" for t in d)")
KAI_SEES=$(jpython "$KL" "any(t['ticket_id']==\"$PT_ID\" for t in d)")
if [ "$NOOR_BLIND" = "True" ] && [ "$KAI_SEES" = "True" ]; then pass; else fail "filtering mismatch (noor-excludes=$NOOR_BLIND, kai-includes=$KAI_SEES)"; fi

step "T44.23" "Sam opens a review on Kai's joke agent (the source collaboration)"
OPEN=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"T44 authz review\",\"text\":\"opening turn\"}}" \
  "$GATEWAY_URL/v1/interactions")
RT_TID=$(jpath "$OPEN" "['thread_id']")
assert_nonempty "$RT_TID"

step "T44.24" "Sam (a party to the review) spawns a task from it — allowed via the central party resolver"
ST=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"title\":\"Review follow-up\",\"body\":\"from the review\",\"source_kind\":\"review\",\"source_id\":\"$RT_TID\"}" \
  "$GATEWAY_URL/v1/tickets")
assert_eq "ok" "$(jpath "$ST" "['status']")"
ST_ID=$(jpath "$ST" "['ticket_id']")

step "T44.25" "Kai (the review's other party) can comment on the source-anchored task"
CM=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"text":"taking this"}' "$GATEWAY_URL/v1/tickets/$ST_ID/comments")
assert_eq "ok" "$(jpath "$CM" "['status']")"

step "T44.26" "Noor (a stranger to the review) cannot spawn a task from it (403)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"title\":\"drive-by\",\"body\":\"x\",\"source_kind\":\"review\",\"source_id\":\"$RT_TID\"}" \
  "$GATEWAY_URL/v1/tickets")
assert_eq "403" "$STATUS"

step "T44.27" "  …and the source-anchored task is invisible to her (GET → 404, list excludes)"
STATUS=$(http_status -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/tickets/$ST_ID")
NL=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$GATEWAY_URL/v1/tickets")
NOOR_BLIND=$(jpython "$NL" "not any(t['ticket_id']==\"$ST_ID\" for t in d)")
if [ "$STATUS" = "404" ] && [ "$NOOR_BLIND" = "True" ]; then pass; else fail "stranger leak (get=$STATUS, list-excludes=$NOOR_BLIND)"; fi

# --- failure path: tenant boundary -----------------------------------------
step "T44.28" "Unauthenticated ticket list is rejected (401, ADR-0031)"
STATUS=$(http_status "$GATEWAY_URL/v1/tickets")
assert_eq "401" "$STATUS"

# === 8. Close and ticket bindings (ADR-0072) ===================================
step "T44.29" "Close the promoted ticket with a resolution → 200"
STATUS=$(http_status -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"resolution":"fixed the leak"}' "$GATEWAY_URL/v1/tickets/$QC_ID/close")
assert_eq "200" "$STATUS"

step "T44.30" "Add a github-issues binding to the agent task → 200 + binding id"
KAI_WS_ID=$(jpath "$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai")" "['workspace_id']")
C44_PI=$(jpath "$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"kind\":\"github\",\"enabled_spines\":[\"tasks\"],\"display_name\":\"e2e-c44 kai gh $(date +%s)\",\"workspace_id\":\"$KAI_WS_ID\",\"credentials\":{\"token\":\"ghp_e2e\"}}" \
  "$GATEWAY_URL/v1/integrations")" "['id']")
BR=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d "{\"adapter_type\":\"github-issues\",\"external_ref\":\"collective/platform/1\",\"is_primary\":true,\"partner_integration_id\":\"$C44_PI\"}" \
  "$GATEWAY_URL/v1/tickets/$TA_ID/bindings")
assert_eq "ok" "$(jpath "$BR" "['status']")"
BRID=$(jpath "$BR" "['id']")
assert_nonempty "$BRID"

step "T44.31" "  …GET /v1/tickets/:id/bindings lists the new binding"
BLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets/$TA_ID/bindings")
HAS=$(jpython "$BLIST" "any(b['id']==\"$BRID\" for b in d['bindings'])")
assert_eq "True" "$HAS"

step "T44.32" "  …DELETE /v1/bindings/ticket/:id removes it"
STATUS=$(http_status -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/bindings/ticket/$BRID")
assert_eq "200" "$STATUS"
BLIST=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/tickets/$TA_ID/bindings")
GONE=$(jpython "$BLIST" "not any(b['id']==\"$BRID\" for b in d['bindings'])")
assert_eq "True" "$GONE"
curl -s -o /dev/null -X DELETE -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/integrations/$C44_PI"

# Cleanup — remove every ticket + project + review thread this script created.
psql_exec -c "DELETE FROM ticket_comments WHERE ticket_id IN (SELECT id FROM tickets WHERE title IN ($TITLES));" >/dev/null
psql_exec -c "DELETE FROM tickets WHERE title IN ($TITLES);" >/dev/null
psql_exec -c "DELETE FROM tickets WHERE project_id='$PID';" >/dev/null 2>&1
psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id='$PID';" >/dev/null 2>&1
psql_exec -c "DELETE FROM projects WHERE id='$PID';" >/dev/null 2>&1
psql_exec -c "
  DELETE FROM notifications WHERE subject_id='$RT_TID';
  DELETE FROM review_turns WHERE thread_id='$RT_TID';
  DELETE FROM review_threads WHERE id='$RT_TID';" >/dev/null 2>&1

print_summary
