#!/usr/bin/env bash
# 76 — Skill and agent changes stay in their workspace (ADR-0062, ADR-0067).
#
# Attaching a skill, re-importing or checking one for updates, and adding an
# agent to a plugin bundle answer 404 for an item of another workspace.
# Removing an agent from a bundle detaches it.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 76 — Workspace ownership =============================="

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
STAMP="$(date +%s)$$"

# call <token> <method> <path> [json]  → echoes the response body
call() {
  curl -s -X "$2" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    ${4:+-d "$4"} "$REGISTRY_URL$3"
}
# code <token> <method> <path> [json]  → echoes the HTTP status
code() {
  http_status -X "$2" -H "Authorization: Bearer $1" -H 'Content-Type: application/json' \
    ${4:+-d "$4"} "$REGISTRY_URL$3"
}
new_agent() { # <token> <workspace> <name>
  jpython "$(call "$1" POST "/v1/workspaces/$2/agents" \
    "{\"name\":\"$3\",\"system_prompt\":\"You answer briefly.\",\"response_field\":\"answer\"}")" \
    "d.get('agent_id') or d.get('id')"
}
new_skill() { # <token> <workspace> <name>
  jpath "$(call "$1" POST "/v1/workspaces/$2/skills" \
    "{\"name\":\"$3\",\"frontmatter\":{\"description\":\"e2e76\"},\"body\":\"Answer briefly.\"}")" "['id']"
}
plugin_of() { psql_exec -c "SELECT coalesce(plugin_id::text,'') FROM agents WHERE id='$1';" | tr -d '[:space:]'; }

cleanup() {
  psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE name LIKE 'e2e76-%';" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name LIKE 'e2e76-%';" >/dev/null
  psql_exec -c "DELETE FROM skills WHERE name LIKE 'e2e76-%';" >/dev/null
  psql_exec -c "DELETE FROM agents WHERE name LIKE 'e2e76-%';" >/dev/null
}
trap cleanup EXIT

KAI_AGENT=$(new_agent "$KAI_TOKEN" kai "e2e76-kai-$STAMP")
KAI_OTHER=$(new_agent "$KAI_TOKEN" kai "e2e76-kai2-$STAMP")
SAM_AGENT=$(new_agent "$SAM_TOKEN" sam "e2e76-sam-$STAMP")
KAI_SKILL=$(new_skill "$KAI_TOKEN" kai "e2e76-kai-$STAMP")
SAM_SKILL=$(new_skill "$SAM_TOKEN" sam "e2e76-sam-$STAMP")

step "T76.0" "Fixtures: agents and skills in two workspaces"
assert_nonempty "$KAI_AGENT$KAI_OTHER$SAM_AGENT$KAI_SKILL$SAM_SKILL"

step "T76.1" "Kai attaches a skill of her own workspace"
assert_eq "201" "$(code "$KAI_TOKEN" POST "/v1/agents/$KAI_AGENT/skills" "{\"skill_id\":\"$KAI_SKILL\"}")"

step "T76.2" "Another workspace's skill is not found"
assert_eq "404" "$(code "$KAI_TOKEN" POST "/v1/agents/$KAI_AGENT/skills" "{\"skill_id\":\"$SAM_SKILL\"}")"
step "T76.2b" "  …and is not linked"
assert_eq "0" "$(psql_count "agent_skills WHERE agent_id='$KAI_AGENT' AND skill_id='$SAM_SKILL'")"

step "T76.3" "Re-import does not find another workspace's skill"
assert_eq "404" "$(code "$KAI_TOKEN" POST "/v1/workspaces/kai/skills/$SAM_SKILL/reimport" '{}')"
step "T76.3b" "Check-update does not find another workspace's skill"
assert_eq "404" "$(code "$KAI_TOKEN" POST "/v1/workspaces/kai/skills/$SAM_SKILL/check-update")"

SAM_PLUGIN_BEFORE=$(plugin_of "$SAM_AGENT")
step "T76.4" "Another workspace's agent cannot be added to a bundle"
assert_eq "404" "$(code "$KAI_TOKEN" POST "/v1/agents/$KAI_AGENT/bundle/members" "{\"agent_id\":\"$SAM_AGENT\"}")"
step "T76.4b" "  …and stays where it was"
assert_eq "$SAM_PLUGIN_BEFORE" "$(plugin_of "$SAM_AGENT")"

step "T76.5" "Kai adds her second agent to the bundle"
assert_eq "200" "$(code "$KAI_TOKEN" POST "/v1/agents/$KAI_AGENT/bundle/members" "{\"agent_id\":\"$KAI_OTHER\"}")"
PLUGIN_ID=$(plugin_of "$KAI_AGENT")

step "T76.5b" "Another workspace's agent cannot lead the plugin"
assert_eq "404" "$(code "$KAI_TOKEN" PATCH "/v1/plugins/$PLUGIN_ID/primary-agent" "{\"agent_id\":\"$SAM_AGENT\"}")"

step "T76.6" "The member list carries no system prompt"
MEMBERS=$(call "$KAI_TOKEN" GET "/v1/agents/$KAI_AGENT/bundle/members")
assert_eq "True" "$(jpython "$MEMBERS" "[a['id'] for a in d['agents']]==['$KAI_OTHER'] and 'system_prompt' not in d['agents'][0]")"

step "T76.7" "Removing the member detaches it"
assert_eq "200" "$(code "$KAI_TOKEN" DELETE "/v1/agents/$KAI_AGENT/bundle/members/$KAI_OTHER")"
step "T76.7b" "  …it is out of the plugin"
assert_eq "" "$(plugin_of "$KAI_OTHER")"
step "T76.7c" "  …and removing it again finds nothing"
assert_eq "404" "$(code "$KAI_TOKEN" DELETE "/v1/agents/$KAI_AGENT/bundle/members/$KAI_OTHER")"

step "T76.8" "The removed agent gets a plugin of its own"
call "$KAI_TOKEN" POST "/v1/agents/$KAI_OTHER/plugin/ensure" >/dev/null
OWN=$(plugin_of "$KAI_OTHER")
assert_eq "True" "$([ -n "$OWN" ] && [ "$OWN" != "$PLUGIN_ID" ] && echo True || echo "False ($OWN)")"

print_summary
