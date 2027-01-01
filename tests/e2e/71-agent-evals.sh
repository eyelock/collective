#!/usr/bin/env bash
# 71 — Agent behavioural evals (ADR-0177, #501).
#
# Where Silver (ch62) proves a SKILL's assertions with a synthetic in-process
# harness that deliberately bypasses ACL resolution, an agent eval asks the agent
# on its REAL /v1/interact path, as the member who runs the test, marked inside
# the gateway as a test: the right to edit admits them, no approval is waited
# for, and nothing counts as live use.
#
# Only a member who can edit an agent may write, run or read its evals. Here Noor
# is given that right over onboarding-guide (a baseline-seeded, always-present
# agent, no demo-seed dependency), saves its shipped starting point
# (tests/evals/agents/onboarding-guide.evals.json) and runs the stored suite, so the engine, River worker, storage, and real dispatch path all prove
# out on every CI run with no ANTHROPIC_API_KEY. Without a key the real-agent
# leg cannot reach status="ok" (no LLM configured; a throwaway collective key
# lets the run start, since a run with no usable key does not), so the run's terminal
# grade is tolerated as failed/error in CI — same posture as ch62 T62.6 — and
# only stricter assertions require a live key (`make test-e2e-71` locally with
# ANTHROPIC_API_KEY set).

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 71 — Agent behavioural evals (ADR-0177) ==============="

step "T71.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T71.0b" "onboarding-guide agent is present"
AGENT_ID=$(psql_exec -c "SELECT id FROM agents WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND name='onboarding-guide';" | tr -d '[:space:]')
CID=0c000000-0000-0000-0000-000000000000
if [ -n "$AGENT_ID" ]; then pass; else fail "missing onboarding-guide — run migrations"; print_summary; exit 1; fi

NOOR_TOKEN=$(acquire_token noor dev)
gw() { # method path [body]
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -X "$method" "$GATEWAY_URL$path" \
      -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" -d "$body"
  else
    curl -s -X "$method" "$GATEWAY_URL$path" \
      -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json"
  fi
}

# Noor owns neither the agent nor a seeded role over it, so revoke_edit removes
# only what this chapter granted. Kai would not do: the seed makes Kai the
# collective.admin. Grant workspace.owner on the agent's workspace (agent:edit)
# and collective.admin (agent:manage_collective, for a collective-owned one).
AGENT_WS=$(psql_exec -c "SELECT workspace_id FROM agents WHERE id='$AGENT_ID';" | tr -d '[:space:]')
grant_edit() {
  psql_exec -c "INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
    SELECT p.id, r.id, s.scope_type, s.scope_id, p.collective_id FROM partners p, roles r,
      (VALUES ('workspace', '$AGENT_WS'::uuid), ('collective', '$CID'::uuid)) AS s(scope_type, scope_id)
    WHERE p.collective_id='$CID' AND p.username='noor' AND r.collective_id IS NULL
      AND r.slug = CASE s.scope_type WHEN 'workspace' THEN 'workspace.owner' ELSE 'collective.admin' END
    ON CONFLICT DO NOTHING;" >/dev/null
}
revoke_edit() {
  psql_exec -c "DELETE FROM role_assignments ra USING partners p, roles r
    WHERE ra.partner_id=p.id AND ra.role_id=r.id AND p.collective_id='$CID' AND p.username='noor'
      AND ((r.slug='workspace.owner' AND ra.scope_id='$AGENT_WS') OR (r.slug='collective.admin' AND ra.scope_id='$CID'));" >/dev/null 2>&1
}
drop_suite() { psql_exec -c "DELETE FROM agent_eval_suites WHERE agent_id='$AGENT_ID';" >/dev/null 2>&1; }
revoke_edit
drop_suite
trap 'revoke_edit; drop_suite' EXIT

estimate_code() { # agent id → the code a run of it must send back
  jpath "$(gw GET "/v1/agents/$1/evals/estimate")" "['estimate_code']"
}
submit() { # agent id → the answer to starting a run with its current estimate
  gw POST "/v1/agents/$1/evals/runs" "{\"estimate_code\":\"$(estimate_code "$1")\"}"
}

code() { # method path [body] → HTTP status only
  curl -s -o /dev/null -w '%{http_code}' -X "$1" "$GATEWAY_URL$2" \
    -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" ${3:+-d "$3"}
}

step "T71.0c" "A member who can only ask the agent is refused on every eval route"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals")"
assert_eq "403" "$(code PUT "/v1/agents/$AGENT_ID/evals" '{"revision":0,"evals":{"evals":[{"id":1,"prompt":"p","checks":[{"type":"no_error"}]}]}}')"
assert_eq "403" "$(code POST "/v1/agents/$AGENT_ID/evals/runs" '{}')"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals/runs")"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals/estimate")"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals/runs/00000000-0000-0000-0000-000000000001")"
# The agent's row in the list of suites the member may run, or MISSING.
suite_row() { # kind id
  jpython "$(gw GET "/v1/evals/suites?limit=100")" \
    "next((json.dumps(s) for s in d if s['kind']=='$1' and s['id']=='$2'), 'MISSING')"
}
psql_exec -c "INSERT INTO agent_eval_suites (collective_id, agent_id, evals_json)
  VALUES ('$CID', '$AGENT_ID', '{\"evals\":[{\"id\":1,\"prompt\":\"p\",\"checks\":[{\"type\":\"no_error\"}]}]}');" >/dev/null
assert_eq "MISSING" "$(suite_row agent "$AGENT_ID")"
grant_edit
assert_eq "1" "$(jpath "$(suite_row agent "$AGENT_ID")" "['cases']")"
drop_suite

# ---- The stored suite ------------------------------------------------------
step "T71.0d" "An editor is offered the shipped starting point, and nothing is stored yet"
SUITE=$(gw GET "/v1/agents/$AGENT_ID/evals")
assert_eq "0" "$(jpath "$SUITE" "['revision']")"
assert_eq "True" "$(jpython "$SUITE" "d['evals'] is None and len(d['example']['evals']) > 0")"
assert_eq "400" "$(code POST "/v1/agents/$AGENT_ID/evals/runs" '{}')"

step "T71.0e" "Saving it stores revision 1; a save from an old revision is refused and changes nothing"
BODY=$(jpython "$SUITE" "json.dumps({'revision': 0, 'evals': d['example']})")
assert_eq "1" "$(jpath "$(gw PUT "/v1/agents/$AGENT_ID/evals" "$BODY")" "['revision']")"
STORED=$(jpython "$(gw GET "/v1/agents/$AGENT_ID/evals")" "json.dumps(d['evals'], sort_keys=True)")
assert_eq "409" "$(code PUT "/v1/agents/$AGENT_ID/evals" '{"revision":0,"evals":{"evals":[{"id":1,"prompt":"overwrite","checks":[{"type":"no_error"}]}]}}')"
assert_eq "$STORED" "$(jpython "$(gw GET "/v1/agents/$AGENT_ID/evals")" "json.dumps(d['evals'], sort_keys=True)")"

# ---- Who pays needs a key ----------------------------------------------------
reset_payer() { psql_exec -c "UPDATE collective_eval_settings SET eval_payer='member' WHERE collective_id='$CID';" >/dev/null 2>&1; }
reset_payer
eval_dummy_key_drop
trap 'eval_dummy_key_drop; reset_payer; revoke_edit; drop_suite' EXIT

step "T71.0f" "With no usable key a run does not start, and says why"
if [ -z "${ANTHROPIC_API_KEY:-}" ]; then
  NOKEY=$(gw POST "/v1/agents/$AGENT_ID/evals/runs" '{}')
  case "$NOKEY" in *"The run didn't start"*) pass;; *) fail "expected a refusal that says why, got: $NOKEY";; esac
  assert_eq "0" "$(psql_exec -c "SELECT count(*) FROM agent_evals WHERE agent_id='$AGENT_ID' AND status='queued';" | tr -d '[:space:]')"
else
  skip "a live platform key is set"
fi
eval_dummy_key "$(acquire_token kai dev)"

# ---- Submit a run ------------------------------------------------------------
step "T71.0g" "The estimate names both models and who pays; a run without its code does not start"
EST=$(gw GET "/v1/agents/$AGENT_ID/evals/estimate")
assert_eq "member:length" "$(jpython "$EST" "d['payer']+':'+d['basis']")"
assert_nonempty "$(jpath "$EST" "['answers']['model']['model']")"
assert_nonempty "$(jpath "$EST" "['grading']['model']['model']")"
assert_eq "True" "$(jpython "$EST" "d['price_status']=='estimated' and d['amount_usd']>0")"
runs_of() { psql_exec -c "SELECT count(*) FROM agent_evals WHERE agent_id='$AGENT_ID';" | tr -d '[:space:]'; }
RUNS_BEFORE=$(runs_of)
assert_eq "428" "$(code POST "/v1/agents/$AGENT_ID/evals/runs" '{}')"
assert_eq "409" "$(code POST "/v1/agents/$AGENT_ID/evals/runs" '{"estimate_code":"not-the-code"}')"
assert_eq "$RUNS_BEFORE" "$(runs_of)"

step "T71.0h" "A run over its maximum cost is refused, returns the estimate and starts nothing"
OVER=$(gw POST "/v1/agents/$AGENT_ID/evals/runs" "{\"estimate_code\":\"$(estimate_code "$AGENT_ID")\",\"max_cost_usd\":0}")
case "$OVER" in *"over the maximum"*) pass;; *) fail "expected an over-maximum refusal, got: $OVER";; esac
assert_eq "True" "$(jpython "$OVER" "d['estimate']['amount_usd']>0")"
assert_eq "400" "$(code POST "/v1/agents/$AGENT_ID/evals/runs" '{"max_cost_usd":"1"}')"
assert_eq "$RUNS_BEFORE" "$(runs_of)"

step "T71.1" "POST /v1/agents/{id}/evals/runs enqueues a run (202)"
SUB=$(submit "$AGENT_ID")
RUN_ID=$(jpath "$SUB" "['run_id']")
assert_nonempty "$RUN_ID"
assert_eq "queued" "$(jpath "$SUB" "['status']")"

step "T71.2" "Poll the run to a terminal status"
RUN_STATUS=""
for _ in $(seq 1 40); do
  POLL=$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$RUN_ID")
  RUN_STATUS=$(jpath "$POLL" "['status']")
  case "$RUN_STATUS" in passed|failed|error) break;; esac
  sleep 1
done
{ [ "$RUN_STATUS" = "passed" ] || [ "$RUN_STATUS" = "failed" ] || [ "$RUN_STATUS" = "error" ]; } && pass || fail "run stuck (status=$RUN_STATUS)"

step "T71.3" "The benchmark carries case counts and the cases list is non-empty"
assert_nonempty "$(jpython "$POLL" "str(d['benchmark'].get('total', d['benchmark'].get('cases_run', '')))")"
assert_nonempty "$(jpython "$POLL" "str(len(d.get('cases',[])))")"

step "T71.4" "Every case dispatched through the real /v1/interact path (each case carries either a graded result or a reachability_error, never neither)"
GRADED_OR_REACHABILITY=$(jpython "$POLL" "all(bool(c.get('reachability_error')) or c.get('total',0) > 0 for c in d.get('cases', []) if not c.get('skipped'))")
assert_eq "True" "$GRADED_OR_REACHABILITY"

step "T71.5" "GET /v1/agents/{id}/evals/runs lists the run, newest first"
LIST=$(gw GET "/v1/agents/$AGENT_ID/evals/runs")
assert_eq "$RUN_ID" "$(jpython "$LIST" "d[0]['run_id']")"

step "T71.6" "A deterministic no_error check passed on any case that reached the agent (live-key-independent proof of the grading engine)"
if [ "$RUN_STATUS" = "passed" ]; then
  assert_eq "True" "$(jpython "$POLL" "any(any(ch.get('type')=='no_error' and ch.get('passed') for ch in c['results'].get('check_results',[])) for c in d.get('cases',[]) if not c.get('skipped'))")"
else
  skip "run status=$RUN_STATUS (no LLM key in CI — the real-agent leg cannot reach status=ok, so cases record a reachability_error instead of a graded check; see chapter header)"
fi

step "T71.6b" "Each failed case gives a reason"
assert_eq "True" "$(jpython "$POLL" "all(bool(c.get('reason')) for c in d.get('cases',[]) if not c.get('skipped') and c.get('passes',0) < max(c.get('total',0),1))")"

step "T71.6c" "The list of suites shows the agent with its newest run"
assert_eq "$RUN_ID" "$(jpath "$(suite_row agent "$AGENT_ID")" "['last_run']['run_id']")"

# ---- Skill versions ---------------------------------------------------------
# A run names the skill versions it tested, and keeps naming them after another
# version is made live.
SKILL_NAME=e2e-c71-versioned
reg() { # method path [body]
  local method="$1" path="$2" body="${3:-}"
  curl -s -X "$method" "$REGISTRY_URL$path" \
    -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" ${body:+-d "$body"}
}
drop_skill() {
  psql_exec -c "DELETE FROM skills WHERE collective_id='$CID' AND name='$SKILL_NAME';" >/dev/null 2>&1
}
run_eval() { # sets RUN_ID and POLL
  local sub status
  sub=$(submit "$AGENT_ID")
  RUN_ID=$(jpath "$sub" "['run_id']")
  for _ in $(seq 1 40); do
    POLL=$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$RUN_ID")
    status=$(jpath "$POLL" "['status']")
    case "$status" in passed|failed|error) return 0;; esac
    sleep 1
  done
}
tested_seq() { # run json → the version of this chapter's skill it names
  jpython "$1" "next((v['seq'] for v in d.get('skill_versions') or [] if v['name']=='$SKILL_NAME'), 'MISSING')"
}
drop_skill
trap 'drop_skill; eval_dummy_key_drop; reset_payer; revoke_edit; drop_suite' EXIT

step "T71.7" "A run names the version of each skill the agent had enabled"
# Noor holds no role on the collective workspace, so grant one to create the skill.
psql_exec -c "INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT p.id, r.id, 'workspace', w.id, w.collective_id FROM partners p, roles r, workspaces w
  WHERE p.collective_id='$CID' AND p.username='noor' AND r.slug='workspace.owner' AND r.collective_id IS NULL
    AND w.collective_id='$CID' AND w.slug='__collective__';" >/dev/null 2>&1
SKILL_ID=$(jpath "$(reg POST "/v1/workspaces/__collective__/skills?collective_id=$CID" \
  "{\"name\":\"$SKILL_NAME\",\"frontmatter\":{\"description\":\"version one\"},\"body\":\"# One\"}")" "['id']")
psql_exec -c "DELETE FROM role_assignments ra USING partners p, workspaces w
  WHERE ra.partner_id=p.id AND p.collective_id='$CID' AND p.username='noor'
    AND ra.scope_id=w.id AND w.collective_id='$CID' AND w.slug='__collective__';" >/dev/null 2>&1
grant_edit
assert_nonempty "$SKILL_ID"
reg POST "/v1/agents/$AGENT_ID/skills?collective_id=$CID" "{\"skill_id\":\"$SKILL_ID\"}" >/dev/null
run_eval
FIRST_RUN=$RUN_ID
assert_eq "1" "$(tested_seq "$POLL")"

step "T71.8" "Making another version live does not change what that run says it tested"
reg PUT "/v1/skills/$SKILL_ID?collective_id=$CID" \
  "{\"name\":\"$SKILL_NAME\",\"frontmatter\":{\"description\":\"version two\"},\"body\":\"# Two\"}" >/dev/null
LIVE=$(reg POST "/v1/skills/$SKILL_ID/live?collective_id=$CID" '{}')
assert_eq "2" "$(jpath "$LIVE" "['live_seq']")"
assert_eq "1" "$(tested_seq "$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$FIRST_RUN")")"
run_eval
assert_eq "2" "$(tested_seq "$POLL")"
assert_eq "1" "$(tested_seq "$(jpython "$(gw GET "/v1/agents/$AGENT_ID/evals/runs")" "json.dumps(next(r for r in d if r['run_id']=='$FIRST_RUN'))")")"

step "T71.8b" "The run is marked out of date while the agent differs, and not once it is back"
mark_of() { # run id → state:changed parts:skills
  jpython "$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$1")" \
    "':'.join([d['mark']['state'], ','.join(d['mark'].get('changed') or []), ','.join(d['mark'].get('skills') or [])])"
}
assert_eq "out_of_date:skills:$SKILL_NAME" "$(mark_of "$FIRST_RUN")"
V1=$(jpython "$(reg GET "/v1/skills/$SKILL_ID/versions?collective_id=$CID")" "next(v['id'] for v in d if v['seq']==1)")
reg POST "/v1/skills/$SKILL_ID/live?collective_id=$CID" "{\"version_id\":\"$V1\"}" >/dev/null
assert_eq "current::" "$(mark_of "$FIRST_RUN")"
psql_exec -c "UPDATE agents SET system_prompt = system_prompt || ' e2e-c71' WHERE id = '$AGENT_ID';" >/dev/null
assert_eq "out_of_date:prompt:" "$(mark_of "$FIRST_RUN")"
psql_exec -c "UPDATE agents SET system_prompt = left(system_prompt, -length(' e2e-c71')) WHERE id = '$AGENT_ID';" >/dev/null
assert_eq "current::" "$(mark_of "$FIRST_RUN")"
psql_exec -c "UPDATE agent_eval_suites SET evals_json = jsonb_set(evals_json, '{evals,0,prompt}',
  to_jsonb((evals_json #>> '{evals,0,prompt}') || ' e2e-c71')) WHERE agent_id = '$AGENT_ID';" >/dev/null
assert_eq "out_of_date:cases:" "$(mark_of "$FIRST_RUN")"
psql_exec -c "UPDATE agent_eval_suites SET evals_json = jsonb_set(evals_json, '{evals,0,prompt}',
  to_jsonb(left(evals_json #>> '{evals,0,prompt}', -length(' e2e-c71')))) WHERE agent_id = '$AGENT_ID';" >/dev/null
assert_eq "current::" "$(mark_of "$FIRST_RUN")"
psql_exec -c "UPDATE agent_evals SET tested = NULL WHERE id = '$FIRST_RUN';" >/dev/null
assert_eq "not_known::" "$(mark_of "$FIRST_RUN")"

step "T71.9" "A run with no recorded versions says so rather than guessing"
psql_exec -c "UPDATE agent_evals SET skill_versions = NULL WHERE id = '$FIRST_RUN';" >/dev/null
assert_eq "True" "$(jpython "$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$FIRST_RUN")" "d['skill_versions'] is None")"

# ---- A test is asked as the runner, and is not live use ----------------------
# A closed agent of Sam's that needs approval, made for this chapter: nobody is
# granted it, and Noor is given the right to edit it and nothing else. It is
# hosted on the mock Partner runtime, so it answers with no LLM key.
: "${MOCK_RUNTIME_URL:=http://localhost:7600}"
CLOSED_NAME=pick-me-some-music
SAM_ID=$(psql_exec -c "SELECT id FROM partners WHERE collective_id='$CID' AND username='sam';" | tr -d '[:space:]')
NOOR_ID=$(psql_exec -c "SELECT id FROM partners WHERE collective_id='$CID' AND username='noor';" | tr -d '[:space:]')
SAM_WS=$(psql_exec -c "SELECT id FROM workspaces WHERE collective_id='$CID' AND slug='sam';" | tr -d '[:space:]')
CLOSED_ID=""
NOOR_GRANT=""
drop_closed() {
  [ -n "$NOOR_GRANT" ] && psql_exec -c "DELETE FROM role_assignments WHERE id='$NOOR_GRANT';" >/dev/null 2>&1
  psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE id='$NOOR_ID';" >/dev/null 2>&1
  [ -n "$CLOSED_ID" ] && psql_exec -c "DELETE FROM agents WHERE id='$CLOSED_ID';" >/dev/null 2>&1
}
trap 'drop_closed; drop_skill; eval_dummy_key_drop; reset_payer; revoke_edit; drop_suite' EXIT
CLOSED_ID=$(psql_exec -c "INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification, response_field, requires_approval, runtime_url)
  VALUES ('$CID', '$SAM_WS', '$SAM_ID', '$CLOSED_NAME', 'assistant', 'answer', true, '$MOCK_RUNTIME_URL') RETURNING id;" | head -1 | tr -d '[:space:]')
NOOR_GRANT=$(psql_exec -c "INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT '$NOOR_ID', r.id, 'workspace', '$SAM_WS', '$CID' FROM roles r WHERE r.slug='workspace.owner' AND r.collective_id IS NULL
  RETURNING id;" | head -1 | tr -d '[:space:]')

# One case that passes and one that cannot.
CLOSED_SUITE='{"revision":0,"evals":{"evals":[{"id":1,"prompt":"e2e-c71 test question one","checks":[{"type":"no_error"}]},{"id":2,"prompt":"e2e-c71 test question two","checks":[{"type":"contains","claim":"e2e-c71-never-said"}]}]}}'

live_counts() { # → live interactions, usage counts, the owner's notifications and approval queue
  psql_exec -c "SELECT concat_ws('/',
    (SELECT count(*) FROM interactions WHERE agent_id='$CLOSED_ID' AND NOT is_test),
    (SELECT COALESCE(sum(interaction_count),0) FROM usage_aggregates WHERE agent_id='$CLOSED_ID'),
    (SELECT count(*) FROM notifications WHERE recipient_id='$SAM_ID'),
    (SELECT count(*) FROM pending_interactions WHERE owner_partner='$SAM_ID'));" | tr -d '[:space:]'
}
test_asks() { psql_exec -c "SELECT count(*) FROM interactions WHERE agent_id='$CLOSED_ID' AND is_test;" | tr -d '[:space:]'; }
access_line() { jpath "$(gw GET "/v1/agents/$CLOSED_ID/evals")" "['access']"; }
wait_run() { # run id → sets POLL
  local status
  for _ in $(seq 1 40); do
    POLL=$(gw GET "/v1/agents/$CLOSED_ID/evals/runs/$1")
    status=$(jpath "$POLL" "['status']")
    case "$status" in passed|failed|error) return 0;; esac
    sleep 1
  done
}
force_retry() { # run id: put a finished run and its job back, as a lost attempt would leave them
  # The run is finished a moment before the queue finishes its job.
  for _ in $(seq 1 20); do
    [ "$(psql_exec -c "SELECT state FROM river_job WHERE kind='agent_eval' AND args->>'run_id'='$1';" | tr -d '[:space:]')" = "completed" ] && break
    sleep 1
  done
  psql_exec -c "UPDATE agent_evals SET status='running' WHERE id='$1';
    UPDATE river_job SET state='available', finalized_at=NULL, scheduled_at=now()
    WHERE kind='agent_eval' AND args->>'run_id'='$1';" >/dev/null
}
job_attempt() { psql_exec -c "SELECT attempt || '/' || max_attempts FROM river_job WHERE kind='agent_eval' AND args->>'run_id'='$1';" | tr -d '[:space:]'; }

step "T71.10" "A live ask of the closed agent is refused, and a request cannot mark itself a test"
ASK="{\"agent_id\":\"$CLOSED_ID\",\"engagement_level\":\"assistant\",\"test\":true,\"payload\":{\"query\":\"e2e-c71 live\",\"test\":true}}"
assert_eq "403" "$(curl -s -o /dev/null -w '%{http_code}' -X POST "$GATEWAY_URL/v1/interactions?test=true" \
  -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" -H "X-Test: true" -H "X-Test-Run: true" -d "$ASK")"
sleep 3
assert_eq "0" "$(test_asks)"

step "T71.11" "An editor who may not ask it tests it, with no approval step"
assert_eq "1" "$(jpath "$(gw PUT "/v1/agents/$CLOSED_ID/evals" "$CLOSED_SUITE")" "['revision']")"
assert_eq "nobody" "$(access_line)"
BEFORE=$(live_counts)
CLOSED_RUN=$(jpath "$(submit "$CLOSED_ID")" "['run_id']")
wait_run "$CLOSED_RUN"
assert_eq "failed" "$(jpath "$POLL" "['status']")"
assert_eq "1/1" "$(jpython "$POLL" "'/'.join(str(c['passes']) for c in d['cases'] if c['case_id']==1) + '/' + str(next(c['total'] for c in d['cases'] if c['case_id']==1))")"

step "T71.12" "The failed case gives its reason, and the passing one gives none"
assert_eq "check failed: contains e2e-c71-never-said" "$(jpython "$POLL" "next(c['reason'] for c in d['cases'] if c['case_id']==2).split(' (')[0]")"
assert_eq "True" "$(jpython "$POLL" "'reason' not in next(c for c in d['cases'] if c['case_id']==1)")"

step "T71.13" "Both asks are tagged tests of Noor's; live counts and the owner's queue do not move"
# The meter and the notifier read on a short poll.
sleep 5
assert_eq "2" "$(test_asks)"
assert_eq "2" "$(psql_exec -c "SELECT count(*) FROM interactions WHERE agent_id='$CLOSED_ID' AND is_test AND caller_partner='$NOOR_ID';" | tr -d '[:space:]')"
assert_eq "$BEFORE" "$(live_counts)"
SAM_LIST=$(curl -s "$GATEWAY_URL/v1/interactions" -H "Authorization: Bearer $(acquire_token sam dev)")
case "$SAM_LIST" in *"e2e-c71 test question"*) fail "the owner's list shows the test";; *) pass;; esac

# Sam owns the agent and Noor runs the test.
usage_of() { # run payer → this agent's usage records as owner:payer, one per distinct pair
  psql_exec -c "SELECT string_agg(DISTINCT COALESCE(owner_partner::text,'none') || ':' || COALESCE(payer,'unset'), ',')
    FROM llm_usage WHERE agent_id='$CLOSED_ID' AND source='eval' AND eval_kind='agent' AND caller_partner='$NOOR_ID';" | tr -d '[:space:]'
}
step "T71.13b" "The runner is billed, not the agent's owner, and the run keeps its payer"
assert_eq "$NOOR_ID:member" "$(usage_of)"
assert_eq "member" "$(jpath "$POLL" "['payer']")"

step "T71.13c" "After the run, its calls are in the ledger under it, and a Partner runtime's cost is not known"
assert_eq "2" "$(psql_exec -c "SELECT count(*) FROM llm_usage WHERE eval_run_id='$CLOSED_RUN';" | tr -d '[:space:]')"
assert_eq "not_known:None" "$(jpython "$(gw GET "/v1/agents/$CLOSED_ID/evals/runs/$CLOSED_RUN")" "d['cost']['status']+':'+str(d['cost']['actual_usd'])")"
assert_eq "not_known:None" "$(jpython "$(gw GET "/v1/agents/$CLOSED_ID/evals/estimate")" "d['answers']['price_status']+':'+str(d['amount_usd'])")"

step "T71.14" "A forced retry asks no finished case again"
force_retry "$CLOSED_RUN"
wait_run "$CLOSED_RUN"
sleep 3
assert_eq "2/3" "$(job_attempt "$CLOSED_RUN")"
assert_eq "failed" "$(jpath "$POLL" "['status']")"
assert_eq "2" "$(test_asks)"

step "T71.15" "A retry asks only the case that was not finished"
psql_exec -c "DELETE FROM agent_eval_cases WHERE eval_id='$CLOSED_RUN' AND case_id=2;" >/dev/null
force_retry "$CLOSED_RUN"
wait_run "$CLOSED_RUN"
sleep 3
assert_eq "3/3" "$(job_attempt "$CLOSED_RUN")"
assert_eq "3" "$(test_asks)"

step "T71.16" "The access line says everyone or only named members, and never fails a test"
psql_exec -c "INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES ('$CID', '$CLOSED_ID', 'partner:$SAM_ID', 'full'), ('$CID', '$CLOSED_ID', 'partner:$(psql_exec -c "SELECT id FROM partners WHERE collective_id='$CID' AND username='kai';" | tr -d '[:space:]')', 'full');" >/dev/null
assert_eq "named_members" "$(access_line)"
psql_exec -c "INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES ('$CID', '$CLOSED_ID', 'collective', 'full');" >/dev/null
assert_eq "everyone" "$(access_line)"

step "T71.16b" "The control: a live ask of the same agent does move those counts"
BEFORE=$(live_counts)
curl -s -o /dev/null -X POST "$GATEWAY_URL/v1/interactions" -H "Authorization: Bearer $(acquire_token kai dev)" \
  -H "Content-Type: application/json" -d "{\"agent_id\":\"$CLOSED_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"e2e-c71 live\"}}"
sleep 5
IFS=/ read -r b_asks b_usage b_notes b_queue <<<"$BEFORE"
IFS=/ read -r a_asks a_usage a_notes a_queue <<<"$(live_counts)"
[ "$a_asks" -gt "$b_asks" ] && [ "$a_usage" -gt "$b_usage" ] && [ "$a_notes" -gt "$b_notes" ] && [ "$a_queue" -gt "$b_queue" ] \
  && pass || fail "a live ask moved $BEFORE only to $a_asks/$a_usage/$a_notes/$a_queue"

step "T71.16c" "With the collective paying, a run's usage names no member"
psql_exec -c "INSERT INTO collective_eval_settings (collective_id, eval_payer) VALUES ('$CID', 'collective')
  ON CONFLICT (collective_id) DO UPDATE SET eval_payer='collective';
  DELETE FROM llm_usage WHERE agent_id='$CLOSED_ID';" >/dev/null
PAID_RUN=$(jpath "$(submit "$CLOSED_ID")" "['run_id']")
wait_run "$PAID_RUN"
sleep 5
assert_eq "collective" "$(jpath "$POLL" "['payer']")"
assert_eq "none:collective" "$(usage_of)"
reset_payer

step "T71.17" "A deactivated owner's run does not start, and says why"
# Noor owns the agent and holds no role over it, so only ownership lets them edit.
psql_exec -c "DELETE FROM role_assignments WHERE id='$NOOR_GRANT';
  UPDATE agents SET owner_partner='$NOOR_ID' WHERE id='$CLOSED_ID';" >/dev/null
OWNED_RUN=$(jpath "$(submit "$CLOSED_ID")" "['run_id']")
wait_run "$OWNED_RUN"
assert_eq "failed" "$(jpath "$POLL" "['status']")"
sleep 3 # let the logger record both asks before they are counted
ASKED=$(test_asks)
psql_exec -c "UPDATE partners SET deactivated_at=now() WHERE id='$NOOR_ID';
  DELETE FROM agent_eval_cases WHERE eval_id='$OWNED_RUN';" >/dev/null
force_retry "$OWNED_RUN"
for _ in $(seq 1 40); do
  [ "$(psql_exec -c "SELECT status FROM agent_evals WHERE id='$OWNED_RUN';" | tr -d '[:space:]')" = "error" ] && break
  sleep 1
done
psql_exec -c "UPDATE partners SET deactivated_at=NULL WHERE id='$NOOR_ID';" >/dev/null
RUN=$(gw GET "/v1/agents/$CLOSED_ID/evals/runs/$OWNED_RUN")
assert_eq "error" "$(jpath "$RUN" "['status']")"
assert_eq "the member who started this run can no longer edit the agent" "$(jpath "$RUN" "['reason']")"
assert_eq "$ASKED" "$(test_asks)"

step "T71.17b" "A Partner runtime that answers nothing leaves the cost not known, not zero"
psql_exec -c "UPDATE agents SET runtime_url='http://localhost:1' WHERE id='$CLOSED_ID';" >/dev/null
DEAD_RUN=$(jpath "$(submit "$CLOSED_ID")" "['run_id']")
wait_run "$DEAD_RUN"
assert_eq "failed" "$(jpath "$POLL" "['status']")"
assert_eq "0" "$(psql_exec -c "SELECT count(*) FROM llm_usage WHERE eval_run_id='$DEAD_RUN';" | tr -d '[:space:]')"
assert_eq "not_known:None" "$(jpython "$(gw GET "/v1/agents/$CLOSED_ID/evals/runs/$DEAD_RUN")" "d['cost']['status']+':'+str(d['cost']['actual_usd'])")"

# ---- The ledger of a run -----------------------------------------------------
# No model key in CI, so no run bills a call: one is put in the ledger by hand, on
# the models the estimate names.
step "T71.18" "A run's actual cost is read from the ledger, and the next estimate uses its tokens"
EST=$(gw GET "/v1/agents/$AGENT_ID/evals/estimate")
A_VENDOR=$(jpath "$EST" "['answers']['model']['vendor']"); A_MODEL=$(jpath "$EST" "['answers']['model']['model']")
G_VENDOR=$(jpath "$EST" "['grading']['model']['vendor']"); G_MODEL=$(jpath "$EST" "['grading']['model']['model']")
LEDGER_RUN=$(psql_exec -c "INSERT INTO agent_evals (agent_id, collective_id, status, usage_calls, failed_calls)
  VALUES ('$AGENT_ID', '$CID', 'passed', 2, 0) RETURNING id;" | head -1 | tr -d '[:space:]')
psql_exec -c "INSERT INTO llm_usage (outbox_id, collective_id, source, vendor, model, input_tokens, output_tokens,
    computed_cost, priced_at, interaction_id, agent_id, eval_run_id, occurred_at)
  VALUES (gen_random_uuid(), '$CID', 'eval', '$A_VENDOR', '$A_MODEL', 10, 10, 0.25, now(), gen_random_uuid(), '$AGENT_ID', '$LEDGER_RUN', now()),
         (gen_random_uuid(), '$CID', 'eval', '$G_VENDOR', '$G_MODEL', 10, 10, 0.5, now(), NULL, '$AGENT_ID', '$LEDGER_RUN', now());" >/dev/null
assert_eq "final:0.75" "$(jpython "$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$LEDGER_RUN")" "d['cost']['status']+':'+str(d['cost']['actual_usd'])")"
assert_eq "last_run" "$(jpath "$(gw GET "/v1/agents/$AGENT_ID/evals/estimate")" "['basis']")"
psql_exec -c "DELETE FROM llm_usage WHERE eval_run_id='$LEDGER_RUN'; DELETE FROM agent_evals WHERE id='$LEDGER_RUN';" >/dev/null

# ---- An owner tests their own agent -----------------------------------------
# The path of docs/tutorial/test-your-agent.md, through the routes its pages
# call: Sam builds an agent open to all, writes the tutorial's case, reads the
# cost and who pays, runs it, then changes the prompt.
OWN_NAME=e2e-c71-own-agent
SAM_TOKEN=$(acquire_token sam dev)
sam() { # base-url method path [body]
  curl -s -X "$2" "$1$3" -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" ${4:+-d "$4"}
}
drop_own() { psql_exec -c "DELETE FROM agents WHERE collective_id='$CID' AND name='$OWN_NAME';" >/dev/null 2>&1; }
drop_own
trap 'drop_own; drop_closed; drop_skill; eval_dummy_key_drop; reset_payer; revoke_edit; drop_suite' EXIT
OWN_ID=$(jpath "$(sam "$REGISTRY_URL" POST /v1/workspaces/sam/agents \
  "{\"name\":\"$OWN_NAME\",\"description\":\"E2E own agent\",\"classification\":\"assistant\",\"response_field\":\"answer\",\"system_prompt\":\"Answer clearly.\"}")" "['agent_id']")
sam "$REGISTRY_URL" PUT "/v1/agents/$OWN_ID/acls" '{"acls":[{"subject":"open","level":"full"}],"reason":"T71.19"}' >/dev/null

step "T71.19" "The owner's new agent has no suite and no example, and the access line says everyone"
OWN=$(sam "$GATEWAY_URL" GET "/v1/agents/$OWN_ID/evals")
assert_eq "everyone:0:True" "$(jpython "$OWN" "':'.join([d['access'], str(d['revision']), str(d['evals'] is None and not d.get('example'))])")"

step "T71.19b" "The owner saves the tutorial's case"
OWN_SUITE='{"revision":0,"evals":{"evals":[{"id":1,"prompt":"What is the capital of France?","expected_output":"A short answer that names Paris.","assertions":["The answer says that the capital of France is Paris"],"checks":[{"type":"contains","claim":"Paris"}]}]}}'
assert_eq "1" "$(jpath "$(sam "$GATEWAY_URL" PUT "/v1/agents/$OWN_ID/evals" "$OWN_SUITE")" "['revision']")"

step "T71.19c" "Before the run: an estimate, both parts, billed to the owner"
EST=$(sam "$GATEWAY_URL" GET "/v1/agents/$OWN_ID/evals/estimate")
assert_eq "member:length:1:True" "$(jpython "$EST" "':'.join([d['payer'], d['basis'], str(d['cases']), str(d['answers']['amount_usd']>0 and d['grading']['amount_usd']>0)])")"
assert_nonempty "$(jpath "$EST" "['answers']['key_source']")"

step "T71.19d" "The run finishes, and describes the agent as it is"
OWN_RUN=$(jpath "$(sam "$GATEWAY_URL" POST "/v1/agents/$OWN_ID/evals/runs" "{\"estimate_code\":\"$(jpath "$EST" "['estimate_code']")\"}")" "['run_id']")
for _ in $(seq 1 40); do
  POLL=$(sam "$GATEWAY_URL" GET "/v1/agents/$OWN_ID/evals/runs/$OWN_RUN")
  case "$(jpath "$POLL" "['status']")" in passed|failed|error) break;; esac
  sleep 1
done
assert_eq "current" "$(jpath "$POLL" "['mark']['state']")"

step "T71.19e" "A new system prompt marks the run out of date, and the old one clears the mark"
own_mark() {
  jpython "$(sam "$GATEWAY_URL" GET "/v1/agents/$OWN_ID/evals/runs/$OWN_RUN")" \
    "d['mark']['state']+':'+','.join(d['mark'].get('changed') or [])"
}
sam "$REGISTRY_URL" PATCH "/v1/agents/$OWN_ID" '{"system_prompt":"Answer with one word only."}' >/dev/null
assert_eq "out_of_date:prompt" "$(own_mark)"
sam "$REGISTRY_URL" PATCH "/v1/agents/$OWN_ID" '{"system_prompt":"Answer clearly."}' >/dev/null
assert_eq "current:" "$(own_mark)"

print_summary
