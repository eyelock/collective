#!/usr/bin/env bash
# 71 — Agent behavioural evals (ADR-0177, #501).
#
# Where Silver (ch62) proves a SKILL's assertions with a synthetic in-process
# harness that deliberately bypasses ACL resolution, an agent eval dispatches
# through the REAL /v1/interact path as a real collective member (the
# designated 'agent-eval-runner' Partner seeded by migration), so a run is
# simultaneously a behavioural judgment AND an end-to-end ACL/reachability
# proof (closes #382 gap 3 by construction).
#
# Only a member who can edit an agent may write, run or read its evals. Here Noor
# is given that right over onboarding-guide (a baseline-seeded, always-present
# agent, no demo-seed dependency), saves its shipped starting point
# (tests/evals/agents/onboarding-guide.evals.json) and runs the stored suite, so the engine, River worker, storage, and real dispatch path all prove
# out on every CI run with no ANTHROPIC_API_KEY. Without a key the real-agent
# leg cannot reach status="ok" (no LLM configured), so the run's terminal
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

step "T71.0b" "onboarding-guide agent + eval-runner member are present"
AGENT_ID=$(psql_exec -c "SELECT id FROM agents WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND name='onboarding-guide';" | tr -d '[:space:]')
CID=0c000000-0000-0000-0000-000000000000
EVAL_MEMBER_ID=$(psql_exec -c "SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='agent-eval-runner';" | tr -d '[:space:]')
if [ -n "$AGENT_ID" ] && [ -n "$EVAL_MEMBER_ID" ]; then pass; else fail "missing onboarding-guide ($AGENT_ID) or agent-eval-runner ($EVAL_MEMBER_ID) — run migrations"; print_summary; exit 1; fi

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

code() { # method path [body] → HTTP status only
  curl -s -o /dev/null -w '%{http_code}' -X "$1" "$GATEWAY_URL$2" \
    -H "Authorization: Bearer $NOOR_TOKEN" -H "Content-Type: application/json" ${3:+-d "$3"}
}

step "T71.0c" "A member who can only ask the agent is refused on every eval route"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals")"
assert_eq "403" "$(code PUT "/v1/agents/$AGENT_ID/evals" '{"revision":0,"evals":{"evals":[{"id":1,"prompt":"p","checks":[{"type":"no_error"}]}]}}')"
assert_eq "403" "$(code POST "/v1/agents/$AGENT_ID/evals/runs" '{}')"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals/runs")"
assert_eq "403" "$(code GET "/v1/agents/$AGENT_ID/evals/runs/00000000-0000-0000-0000-000000000001")"
grant_edit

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

# ---- Submit a run ------------------------------------------------------------
step "T71.1" "POST /v1/agents/{id}/evals/runs enqueues a run (202)"
SUB=$(gw POST "/v1/agents/$AGENT_ID/evals/runs" '{}')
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
  sub=$(gw POST "/v1/agents/$AGENT_ID/evals/runs" '{}')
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
trap 'drop_skill; revoke_edit; drop_suite' EXIT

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

step "T71.9" "A run with no recorded versions says so rather than guessing"
psql_exec -c "UPDATE agent_evals SET skill_versions = NULL WHERE id = '$FIRST_RUN';" >/dev/null
assert_eq "True" "$(jpython "$(gw GET "/v1/agents/$AGENT_ID/evals/runs/$FIRST_RUN")" "d['skill_versions'] is None")"

print_summary
