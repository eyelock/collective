#!/usr/bin/env bash
# 62 — Silver grade: on-demand eval loop (ADR-0140, S3).
#
# A Partner authors an evals/evals.json suite, runs a Silver eval (each case runs
# twice — skill-injected vs baseline — graded by deterministic checks and an LLM
# judge), polls the background River job to completion, and reads the scorecard.
# On a pass the derived grade flips to silver.
#
# The chapter uses a deterministic `no_error` CHECK (graded in Go). A check still
# needs an answer to grade: without ANTHROPIC_API_KEY every model call fails, so
# the run completes as 'failed' and the scorecard says the call failed (ADR-0159
# §2). The engine, job runner and scorecard are proven on every CI run; the
# passing check and the grade flip need a key. Assertion (LLM-judge) grading is
# unit-tested in the gateway.
#
# Live run: `make test-e2e-62`.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 62 — Silver grade (ADR-0140) ========================="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-62-XXXXXX")
trap 'rm -rf "$WORK_DIR"; eval_dummy_key_drop' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T62.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T62.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

NOOR_ID="00000000-0000-0000-0000-000000000002"
drop_noor_coadmin() {
  psql_exec -c "DELETE FROM role_assignments WHERE scope_type = 'workspace'
                AND scope_id = (SELECT id FROM workspaces WHERE slug = 'kai')
                AND partner_id = '$NOOR_ID';" >/dev/null
}

# Deterministic re-runs.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
drop_noor_coadmin
if [ -n "$KAI_WS_ID" ]; then
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='silver-canary';" >/dev/null
  psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='silver-advisor' AND workspace_id='$KAI_WS_ID');" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name='silver-advisor' AND workspace_id='$KAI_WS_ID';" >/dev/null
fi

declare -A LOGGED_IN
cli_as() {
  local user="$1"; shift
  local dir="$BIN_DIR/$user"
  if [ -z "${LOGGED_IN[$user]:-}" ]; then
    COLLECTIVE_CONFIG_DIR="$dir" KEYCLOAK_URL="$KEYCLOAK_URL" REALM="$REALM" \
      CLIENT_ID="$CLIENT_ID" "$BIN" login -user "$user" -password dev >/dev/null 2>&1
    LOGGED_IN[$user]=1
  fi
  COLLECTIVE_CONFIG_DIR="$dir" REGISTRY_URL="$REGISTRY_URL" "$BIN" "$@"
}
KAI_TOKEN=$(acquire_token kai dev)
eval_dummy_key "$KAI_TOKEN"

gw() { # method path [body]
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -X "$method" "$GATEWAY_URL$path" \
      -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d "$body"
  else
    curl -s -X "$method" "$GATEWAY_URL$path" \
      -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json"
  fi
}

# ---- Create a spec-valid skill ---------------------------------------------
step "T62.1" "Kai creates a plugin + a spec-valid skill"
PLUGIN=$(cli_as kai plugin create -name "silver-advisor" -description "Silver canary")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
BODY_FILE="$WORK_DIR/body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Greeting rule
When greeted, reply warmly and concisely.
SKILLEOF
SKILL=$(cli_as kai plugin skill create -plugin "$PLUGIN_ID" -name "silver-canary" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"A friendly greeter, for Silver eval testing."}')
SKILL_ID=$(jpath "$SKILL" "['id']")
assert_nonempty "$SKILL_ID"

# ---- Author the eval suite --------------------------------------------------
step "T62.2" "PUT /v1/skills/{id}/evals saves the suite"
EVALS='{"evals":[{"id":1,"prompt":"Say hello.","expected_output":"a brief greeting","checks":[{"type":"no_error"}]}]}'
SAVE=$(gw PUT "/v1/skills/$SKILL_ID/evals" "{\"evals\":$EVALS}")
assert_eq "saved" "$(jpath "$SAVE" "['status']")"

step "T62.2b" "GET /v1/skills/{id}/evals returns the stored cases + threshold"
GOT=$(gw GET "/v1/skills/$SKILL_ID/evals")
assert_nonempty "$(jpython "$GOT" "d['evals']['evals'][0]['prompt']")"

step "T62.2c" "Invalid suite (no assertions or checks) is rejected with per-case errors"
BAD=$(gw PUT "/v1/skills/$SKILL_ID/evals" '{"evals":{"evals":[{"id":1,"prompt":"x"}]}}')
assert_nonempty "$(jpython "$BAD" "d.get('case_errors',[{}])[0].get('message','')")"

# ---- Run Silver -------------------------------------------------------------
step "T62.3" "POST /v1/skills/{id}/evals/runs (tier=silver) enqueues a run (202)"
SUB=$(gw POST "/v1/skills/$SKILL_ID/evals/runs?bypass=1" "$(run_body "$KAI_TOKEN" "$SKILL_ID" silver)")
RUN_ID=$(jpath "$SUB" "['run_id']")
assert_nonempty "$RUN_ID"
assert_eq "queued" "$(jpath "$SUB" "['status']")"

step "T62.4" "Poll the run to a terminal status"
RUN_STATUS=""
for _ in $(seq 1 40); do
  POLL=$(gw GET "/v1/skills/$SKILL_ID/evals/runs/$RUN_ID")
  RUN_STATUS=$(jpath "$POLL" "['status']")
  case "$RUN_STATUS" in passed|failed|error) break;; esac
  sleep 1
done
{ [ "$RUN_STATUS" = "passed" ] || [ "$RUN_STATUS" = "failed" ]; } && pass || fail "run stuck (status=$RUN_STATUS)"

step "T62.5" "Scorecard carries the benchmark delta + applied threshold + cases"
assert_nonempty "$(jpython "$POLL" "str(d['benchmark']['run_summary']['with_skill']['pass_rate'])")"
assert_nonempty "$(jpython "$POLL" "str(d['applied_threshold'])")"
assert_eq "1" "$(jpython "$POLL" "str(len(d.get('cases',[])))")"

step "T62.5b" "The check passed with the skill, or the scorecard says the model call failed"
DISPATCH_ERROR=$(jpython "$POLL" "d['cases'][0]['results'].get('dispatch_error','')")
if [ -n "$DISPATCH_ERROR" ]; then
  assert_eq "failed" "$RUN_STATUS"
  assert_eq "0" "$(jpython "$POLL" "str(d['cases'][0]['with_passes'])")"
else
  assert_eq "True" "$(jpython "$POLL" "bool(d['cases'][0]['results']['check_results'][0]['passed'])")"
fi

# ---- Versions (ADR-0186): the run graded a draft; making it live is separate --
skill_json() { curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID" -H "Authorization: Bearer $1"; }

step "T62.6" "Saving evals left v1 live: the Silver run graded the edits as draft v2"
SK=$(skill_json "$KAI_TOKEN")
assert_eq "True" "$(jpython "$SK" "d['versions']['unpublished_changes']")"
assert_eq "1" "$(jpython "$SK" "d['versions']['live']['seq']")"
assert_eq "2" "$(jpython "$SK" "d['versions']['draft']['seq']")"
if [ "$RUN_STATUS" = "passed" ]; then
  assert_eq "silver" "$(jpython "$SK" "d['versions']['draft']['lifecycle']['grade']")"
  step "T62.6b" "  …and live is not graded by the draft's pass"
  assert_eq "" "$(jpath "$SK" "['grade']")"
else
  skip "run status=$RUN_STATUS (no LLM key in CI) — draft grade not asserted"
fi

step "T62.6c" "A co-admin can edit but cannot make changes live (skill:publish is the owner's)"
curl -s -X POST -H 'Content-Type: application/json' \
  -d '{"username":"noor","role_slug":"workspace.co_admin"}' \
  -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/workspaces/kai/members" >/dev/null
NOOR_TOKEN=$(acquire_token noor dev)
assert_eq "False" "$(jpython "$(skill_json "$NOOR_TOKEN")" "d['versions']['can_publish']")"
assert_eq "403" "$(http_status -X POST -H "Authorization: Bearer $NOOR_TOKEN" "$REGISTRY_URL/v1/skills/$SKILL_ID/live")"
drop_noor_coadmin

step "T62.7" "Kai makes the draft live: v2 is live, the switch is logged"
assert_eq "True" "$(jpython "$(cli_as kai plugin skill make-live -skill "$SKILL_ID")" "d['changed']")"
SK=$(skill_json "$KAI_TOKEN")
assert_eq "2" "$(jpython "$SK" "d['versions']['live']['seq']")"
assert_eq "False" "$(jpython "$SK" "d['versions']['unpublished_changes']")"
HIST=$(curl -s "$REGISTRY_URL/v1/skills/$SKILL_ID/live-history" -H "Authorization: Bearer $KAI_TOKEN")
assert_eq "1->2 kai" "$(jpython "$HIST" "f\"{d[0]['from_seq']}->{d[0]['to_seq']} {d[0]['actor_username']}\"")"

step "T62.7b" "  …and the grade comes with it: same content, same evidence"
if [ "$RUN_STATUS" = "passed" ]; then
  assert_eq "silver" "$(jpath "$SK" "['grade']")"
else
  [ "$(jpath "$SK" "['grade']")" != "silver" ] && pass || fail "a run that did not pass earned silver"
fi

step "T62.8" "Rolling back points live at v1 again, with v1's own (empty) grade"
V1=$(jpython "$(cli_as kai plugin skill versions -skill "$SKILL_ID")" "[v['id'] for v in d if v['seq']==1][0]")
cli_as kai plugin skill make-live -skill "$SKILL_ID" -version "$V1" -reason "e2e rollback" >/dev/null
SK=$(skill_json "$KAI_TOKEN")
assert_eq "1" "$(jpython "$SK" "d['versions']['live']['seq']")"
assert_eq "" "$(jpath "$SK" "['grade']")"

step "T62.9" "GET /v1/skills/{id}/evals/runs lists the run, newest first"
LIST=$(gw GET "/v1/skills/$SKILL_ID/evals/runs")
assert_eq "silver" "$(jpython "$LIST" "d[0]['kind']")"

step "T62.10" "GET /v1/evals/suites lists the skill with its newest run, and each failed case has a reason"
ROW=$(jpython "$(gw GET "/v1/evals/suites?limit=100")" "next((json.dumps(s) for s in d if s['id']=='$SKILL_ID'), 'MISSING')")
assert_eq "skill:silver:$RUN_ID" "$(jpython "$ROW" "d['kind']+':'+d['last_run']['tier']+':'+d['last_run']['run_id']")"
assert_eq "True" "$(jpython "$(gw GET "/v1/skills/$SKILL_ID/evals/runs/$RUN_ID")" "all(bool(c.get('reason')) for c in d.get('cases',[]) if not c.get('skipped') and c.get('with_passes',0) < max(c.get('total',0),1))")"

print_summary
