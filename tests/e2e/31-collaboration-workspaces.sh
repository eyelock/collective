#!/usr/bin/env bash
# 31 — Collaboration workspaces (Phase 3 #3 — FR23/FR48/FR49 + ADR-0072).
#
# Walks the project lifecycle as the PRD sells it: Sam assembles a project,
# brings in another Partner (Noor) and an agent (Kai's), then the group tracks
# structured work. Under ADR-0072 the Tasks domain is unified onto the
# gateway-owned `tickets` table — the registry's project task/deliverable
# endpoints (and tables) are gone. Structured work is now a ticket created
# INTO the project (POST /v1/tickets with project_id), moved across the new
# status vocab (todo→in_progress→done), and read back via GET /v1/tickets.
# Verifies the composed overview (members + agents only — no tasks/deliverables),
# a member's read access, and the FR23 suggestion endpoint. Failure paths cover
# the tenant-isolation boundary (401) and project-scoped RBAC (403), plus a
# create-validation 400 against the new gateway endpoint.
#
#   FR48  registry POST /v1/projects + /members         multi-Partner assembly
#   FR49  registry POST /v1/projects/{slug}/agents      agent present directly
#   ADR-0072  gateway tickets (project_id-scoped)        structured shared work
#   FR23  gateway  GET  /v1/projects/suggestions         Concierge suggestion

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 31 — Collaboration workspaces  ======================="

PSLUG="e2e-collab"

SAM_TOKEN=$(acquire_token sam)
KAI_TOKEN=$(acquire_token kai)
NOOR_TOKEN=$(acquire_token noor)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

step "T31.0" "Sam, Kai, and Noor acquire tokens"
if [ -n "$SAM_TOKEN" ] && [ -n "$KAI_TOKEN" ] && [ -n "$NOOR_TOKEN" ]; then pass; else fail "token fetch failed"; fi

# Clean any residue from a prior run so the create is deterministic. Tickets
# reference projects via project_id; clear them first, then the project's
# role_assignments (no FK at project scope), then the project itself.
psql_exec -c "DELETE FROM ticket_comments WHERE ticket_id IN (SELECT t.id FROM tickets t JOIN projects p ON p.id=t.project_id WHERE p.slug='$PSLUG');" >/dev/null 2>&1
psql_exec -c "DELETE FROM tickets WHERE project_id IN (SELECT id FROM projects WHERE slug='$PSLUG');" >/dev/null 2>&1
psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id IN (SELECT id FROM projects WHERE slug='$PSLUG');" >/dev/null 2>&1
psql_exec -c "DELETE FROM projects WHERE slug='$PSLUG';" >/dev/null 2>&1

# --- FR48: assemble a multi-Partner project --------------------------------
step "T31.1" "Sam creates a collaboration project (becomes project.owner)"
CREATE=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"slug\":\"$PSLUG\",\"display_name\":\"E2E Collab\",\"description\":\"renovation e2e\"}" \
  "$REGISTRY_URL/v1/projects")
assert_eq "ok" "$(jpath "$CREATE" "['status']")"
PID=$(jpath "$CREATE" "['project_id']")

step "T31.2" "Sam adds Noor as a project member (FR48)"
ADDM=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"username":"noor","role_slug":"project.member"}' \
  "$REGISTRY_URL/v1/projects/$PSLUG/members")
assert_eq "ok" "$(jpath "$ADDM" "['status']")"

step "T31.3" "Sam admits Kai's agent as a member — present directly (FR49)"
ADDA=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}" \
  "$REGISTRY_URL/v1/projects/$PSLUG/agents")
assert_eq "ok" "$(jpath "$ADDA" "['status']")"

# --- ADR-0072: structured shared work as a project-scoped ticket ------------
step "T31.4" "Sam creates a task INTO the project, assigned to the agent member (ADR-0072)"
TASK=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"project_id\":\"$PID\",\"title\":\"Draft the renovation timeline\",\"body\":\"sketch phases\",\"assignee_agent\":\"$JOKE_ID\"}" \
  "$GATEWAY_URL/v1/tickets")
assert_eq "ok" "$(jpath "$TASK" "['status']")"
TASK_ID=$(jpath "$TASK" "['ticket_id']")

step "T31.5" "Sam promotes the draft to a committed ticket (ADR-0072 lifecycle)"
PROM=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  "$GATEWAY_URL/v1/tickets/$TASK_ID/promote")
assert_eq "ticket" "$(jpath "$PROM" "['lifecycle']")"

step "T31.6" "Sam moves the task todo→in_progress, then →done (new status vocab)"
curl -s -X PATCH -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"status":"in_progress"}' "$GATEWAY_URL/v1/tickets/$TASK_ID" >/dev/null
UPD=$(curl -s -X PATCH -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d '{"status":"done"}' "$GATEWAY_URL/v1/tickets/$TASK_ID")
assert_eq "ok" "$(jpath "$UPD" "['status']")"

step "T31.7" "GET /v1/tickets?project_id=<uuid> returns the task, status=done, agent-assigned"
LIST=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/tickets?project_id=$PID")
HAS=$(jpython "$LIST" "any(t['ticket_id']==\"$TASK_ID\" and t['status']=='done' and t.get('assignee_agent')==\"$JOKE_ID\" and t.get('project_id')==\"$PID\" for t in d)")
assert_eq "True" "$HAS"

# --- composed overview (members + agents only — ADR-0072) ------------------
step "T31.8" "Project overview composes members + agent (no tasks/deliverables keys)"
OV=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/projects/$PSLUG")
HAS=$(jpython "$OV" "len(d['partner_members'])>=2 and len(d['agent_members'])==1 and 'tasks' not in d and 'deliverables' not in d")
assert_eq "True" "$HAS"

step "T31.9" "  …the agent appears as the project's admitted agent member (FR49 payoff)"
ASG=$(jpython "$OV" "any(a.get('agent_id')==\"$JOKE_ID\" for a in d['agent_members'])")
assert_eq "True" "$ASG"

step "T31.10" "Noor (a member) can read the project via project:read (RBAC)"
NOV=$(curl -s -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/projects/$PSLUG")
assert_eq "$PSLUG" "$(jpath "$NOV" "['project']['slug']")"

# --- FR23: Concierge suggestion endpoint (read-side derivation) -------------
step "T31.11" "FR23 suggestion endpoint responds for Sam (gateway, read-side)"
SUG=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$GATEWAY_URL/v1/projects/suggestions")
HASK=$(jpython "$SUG" "'suggested' in d")
assert_eq "True" "$HASK"

# --- failure paths ----------------------------------------------------------
step "T31.12" "Unauthenticated project list is rejected (401, ADR-0031)"
STATUS=$(http_status "$REGISTRY_URL/v1/projects")
assert_eq "401" "$STATUS"

step "T31.13" "A non-member (Kai) is denied project:read (403, ADR-0015)"
STATUS=$(http_status -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/projects/$PSLUG")
assert_eq "403" "$STATUS"

step "T31.14" "Creating a ticket with no title/body is rejected (400, gateway)"
STATUS=$(http_status -X POST -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"project_id\":\"$PID\"}" "$GATEWAY_URL/v1/tickets")
assert_eq "400" "$STATUS"

# Cleanup — drop the project's tickets (no ON-DELETE cascade from projects to
# tickets), then the project-scope role_assignments (no FK), then the project.
psql_exec -c "DELETE FROM ticket_comments WHERE ticket_id IN (SELECT id FROM tickets WHERE project_id='$PID');" >/dev/null
psql_exec -c "DELETE FROM tickets WHERE project_id='$PID';" >/dev/null
psql_exec -c "DELETE FROM role_assignments WHERE scope_type='project' AND scope_id='$PID';" >/dev/null
psql_exec -c "DELETE FROM projects WHERE id='$PID';" >/dev/null

print_summary
