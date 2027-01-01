#!/usr/bin/env bash
# 78 — The evals:run access token (ADR-0198, #40).
#
# A token that can only run evals and read their results. This chapter calls
# every gateway route with one: the four actions answer, and on every other
# route it gets no more than a caller with no credential. Noor makes the token
# and is given the right to edit onboarding-guide, whose evals it runs.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 78 — A token that only runs evals (ADR-0198) ========="

CID=0c000000-0000-0000-0000-000000000000
AGENT_ID=$(psql_exec -c "SELECT id FROM agents WHERE collective_id='$CID' AND name='onboarding-guide';" | tr -d '[:space:]')
AGENT_WS=$(psql_exec -c "SELECT workspace_id FROM agents WHERE id='$AGENT_ID';" | tr -d '[:space:]')
NOOR_TOKEN=$(acquire_token noor dev)
KAI_TOKEN=$(acquire_token kai dev)
PLUGIN_NAME="e2e-evals-token"

cleanup() {
  eval_dummy_key_drop
  psql_exec -c "UPDATE collective_eval_settings SET eval_payer='member' WHERE collective_id='$CID';
    UPDATE partners SET deactivated_at=NULL WHERE collective_id='$CID' AND username='noor';
    DELETE FROM agent_eval_suites WHERE agent_id='$AGENT_ID';
    DELETE FROM partner_tokens WHERE name LIKE 'e2e-evtok-%';
    DELETE FROM skills WHERE name='evals-token-canary';
    DELETE FROM plugins WHERE name='$PLUGIN_NAME';
    DELETE FROM role_assignments ra USING partners p, roles r
      WHERE ra.partner_id=p.id AND ra.role_id=r.id AND p.collective_id='$CID' AND p.username='noor'
        AND ((r.slug='workspace.owner' AND ra.scope_id='$AGENT_WS') OR (r.slug='collective.admin' AND ra.scope_id='$CID'));" >/dev/null 2>&1
}
cleanup
trap cleanup EXIT

step "T78.0" "Noor can edit the agent, and it has a suite"
psql_exec -c "INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT p.id, r.id, s.scope_type, s.scope_id, p.collective_id FROM partners p, roles r,
    (VALUES ('workspace', '$AGENT_WS'::uuid), ('collective', '$CID'::uuid)) AS s(scope_type, scope_id)
  WHERE p.collective_id='$CID' AND p.username='noor' AND r.collective_id IS NULL
    AND r.slug = CASE s.scope_type WHEN 'workspace' THEN 'workspace.owner' ELSE 'collective.admin' END
  ON CONFLICT DO NOTHING;
  INSERT INTO agent_eval_suites (collective_id, agent_id, evals_json)
  VALUES ('$CID', '$AGENT_ID', '{\"evals\":[{\"id\":1,\"prompt\":\"p\",\"checks\":[{\"type\":\"no_error\"}]}]}');" >/dev/null
assert_nonempty "$AGENT_ID"

TOKENS="$REGISTRY_URL/v1/workspaces/noor/tokens?collective_id=c0"
make_token() { # JSON body → "<status> <body>"
  curl -s -w '\n%{http_code}' -X POST "$TOKENS" -H "Authorization: Bearer $NOOR_TOKEN" \
    -H "Content-Type: application/json" -d "$1"
}
status_of() { printf '%s' "$1" | tail -n1; }
body_of() { printf '%s' "$1" | sed '$d'; }
in_days() { python3 -c "import datetime as d; print((d.datetime.now(d.timezone.utc)+d.timedelta(days=$1)).strftime('%Y-%m-%dT%H:%M:%SZ'))"; }

step "T78.1" "An unknown scope, or evals:run without an end date within 90 days, makes no token"
assert_eq "400" "$(status_of "$(make_token '{"name":"e2e-evtok-x","scope":"admin"}')")"
assert_eq "400" "$(status_of "$(make_token '{"name":"e2e-evtok-x","scope":"evals:run"}')")"
assert_eq "400" "$(status_of "$(make_token "{\"name\":\"e2e-evtok-x\",\"scope\":\"evals:run\",\"expires_at\":\"$(in_days 91)\"}")")"
assert_eq "400" "$(status_of "$(make_token "{\"name\":\"e2e-evtok-x\",\"scope\":\"evals:run\",\"expires_at\":\"$(in_days -1)\"}")")"
assert_eq "0" "$(psql_count "partner_tokens WHERE name='e2e-evtok-x'")"

MADE=$(make_token "{\"name\":\"e2e-evtok-run\",\"scope\":\"evals:run\",\"expires_at\":\"$(in_days 30)\"}")
EVT=$(jpath "$(body_of "$MADE")" "['token']")
EVT_ID=$(jpath "$(body_of "$MADE")" "['id']")
MADE=$(make_token '{"name":"e2e-evtok-read"}')
READ_TOKEN=$(jpath "$(body_of "$MADE")" "['token']")
step "T78.2" "Noor makes an evals token and a workspace token"
assert_nonempty "$EVT"
assert_nonempty "$READ_TOKEN"

# ---- Every gateway route -----------------------------------------------------
UUID=00000000-0000-0000-0000-000000000001
call() { # method path token ("" = none) [body] → status
  curl -s -o /dev/null --max-time 5 -w '%{http_code}' -X "$1" "$GATEWAY_URL$2" \
    ${3:+-H "Authorization: Bearer $3"} -H "Content-Type: application/json" ${4:+-d "$4"}
}
ROUTES=$(grep -ohE 'mux\.Handle(Func)?\("[A-Z]+ [^"]+"' "$ROOT"/services/gateway/*.go | sed -E 's/.*\("//; s/"$//')
EVAL_ROUTE='^/v1/(skills|agents)/\{id\}/evals/(estimate|runs|runs/\{run_id\})$'

step "T78.3" "On every other route an evals token gets what a caller with no credential gets"
others=0
wrong=""
while read -r method pattern; do
  if [[ "$pattern" =~ $EVAL_ROUTE ]] && { [ "$method" = GET ] || [[ "$pattern" == */runs ]]; }; then
    continue
  fi
  path=$(printf '%s' "$pattern" | sed -E "s/\{adapter\}/slack/; s/\{[a-z_]*id\}/$UUID/g; s/\{[a-z_]+\}/x/g")
  anon=$(call "$method" "$path" "")
  with=$(call "$method" "$path" "$EVT")
  others=$((others + 1))
  [ "$anon" = "$with" ] || wrong="$wrong [$method $pattern: $anon without, $with with]"
done <<<"$ROUTES"
if [ -z "$wrong" ] && [ "$others" -gt 150 ]; then pass; else fail "$others routes;$wrong"; fi

step "T78.4" "It reads no suite and no list of suites"
assert_eq "401" "$(call GET "/v1/agents/$AGENT_ID/evals" "$EVT")"
assert_eq "401" "$(call PUT "/v1/agents/$AGENT_ID/evals" "$EVT" '{}')"
assert_eq "401" "$(call GET "/v1/skills/$UUID/evals" "$EVT")"
assert_eq "401" "$(call GET "/v1/evals/suites" "$EVT")"

# ---- The four actions --------------------------------------------------------
curl -s -o /dev/null -X PUT "$GATEWAY_URL/v1/evals/settings" -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" -d '{"eval_payer":"collective"}'
eval_dummy_key "$KAI_TOKEN"
evt() { # method path [body]
  curl -s -X "$1" "$GATEWAY_URL$2" -H "Authorization: Bearer $EVT" -H "Content-Type: application/json" ${3:+-d "$3"}
}
RUNS="/v1/agents/$AGENT_ID/evals/runs"

step "T78.5" "Estimate"
EST=$(evt GET "/v1/agents/$AGENT_ID/evals/estimate")
CODE=$(jpath "$EST" "['estimate_code']")
assert_nonempty "$CODE"

step "T78.6" "A run with no maximum cost is refused and starts nothing"
NOMAX=$(evt POST "$RUNS" "{\"estimate_code\":\"$CODE\"}")
case "$NOMAX" in *"needs max_cost_usd"*) pass;; *) fail "expected a refusal, got: $NOMAX";; esac
assert_eq "0" "$(psql_count "agent_evals WHERE token_id='$EVT_ID'")"

step "T78.7" "With one it starts, and the run names the token"
RUN_ID=$(jpath "$(evt POST "$RUNS" "{\"estimate_code\":\"$CODE\",\"max_cost_usd\":1000}")" "['run_id']")
assert_nonempty "$RUN_ID"
step "T78.8" "List and read"
assert_eq "e2e-evtok-run" "$(jpython "$(evt GET "$RUNS")" "next((r.get('token_name') for r in d if r['run_id']=='$RUN_ID'), '')")"
assert_eq "e2e-evtok-run" "$(jpath "$(evt GET "$RUNS/$RUN_ID")" "['token_name']")"

# ---- The other way round -----------------------------------------------------
step "T78.9" "The eval routes refuse a token with another scope"
assert_eq "401" "$(call GET "$RUNS" "$READ_TOKEN")"
assert_eq "401" "$(call POST "$RUNS" "$READ_TOKEN" '{}')"

step "T78.10" "The skills git address refuses an evals token and takes the workspace one"
PLUGIN_ID=$(jpath "$(curl -s -X POST "$REGISTRY_URL/v1/workspaces/noor/plugins?collective_id=c0" \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d "{\"name\":\"$PLUGIN_NAME\",\"description\":\"token check\"}")" "['id']")
GIT_BASE="$REGISTRY_URL/git/c0/noor/$PLUGIN_ID"
git_st() { curl -s -o /dev/null --max-time 10 -w '%{http_code}' -u "noor:$1" "$GIT_BASE$2"; }
assert_eq "200" "$(git_st "$READ_TOKEN" "/info/refs?service=git-upload-pack")"
assert_eq "401" "$(git_st "$EVT" "/info/refs?service=git-upload-pack")"
assert_eq "401" "$(git_st "$EVT" "?format=zip")"

step "T78.10b" "The same four actions on a skill"
SKILL_ID=$(jpath "$(curl -s -X POST "$REGISTRY_URL/v1/plugins/$PLUGIN_ID/skills?collective_id=c0" \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" \
  -d '{"name":"evals-token-canary","body":"# Rule\nAnswer in one word.","frontmatter":{"name":"evals-token-canary","description":"Answers in one word. Use when a one-word answer is wanted."}}')" "['id']")
assert_nonempty "$SKILL_ID"
SKILL_CODE=$(jpath "$(evt GET "/v1/skills/$SKILL_ID/evals/estimate?tier=bronze")" "['estimate_code']")
assert_nonempty "$SKILL_CODE"
SKILL_RUN=$(jpath "$(evt POST "/v1/skills/$SKILL_ID/evals/runs" "{\"tier\":\"bronze\",\"estimate_code\":\"$SKILL_CODE\",\"max_cost_usd\":1000}")" "['eval_id']")
assert_nonempty "$SKILL_RUN"
assert_eq "e2e-evtok-run" "$(jpython "$(evt GET "/v1/skills/$SKILL_ID/evals/runs")" "next((r.get('token_name') for r in d if r['run_id']=='$SKILL_RUN'), '')")"
assert_eq "e2e-evtok-run" "$(jpath "$(evt GET "/v1/skills/$SKILL_ID/evals/runs/$SKILL_RUN")" "['token_name']")"

step "T78.11" "A deactivated member's token stops at the next request"
psql_exec -c "UPDATE partners SET deactivated_at=now() WHERE collective_id='$CID' AND username='noor';" >/dev/null
assert_eq "401" "$(call GET "$RUNS" "$EVT")"
psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE collective_id='$CID' AND username='noor';" >/dev/null
assert_eq "200" "$(call GET "$RUNS" "$EVT")"

step "T78.12" "So does a revoked one, and the run keeps its name"
assert_eq "200" "$(http_status -X DELETE "$REGISTRY_URL/v1/workspaces/noor/tokens/$EVT_ID?collective_id=c0" -H "Authorization: Bearer $NOOR_TOKEN")"
assert_eq "401" "$(call GET "$RUNS" "$EVT")"
assert_eq "e2e-evtok-run" "$(psql_exec -c "SELECT token_name FROM agent_evals WHERE id='$RUN_ID';" | tr -d '[:space:]')"

print_summary
