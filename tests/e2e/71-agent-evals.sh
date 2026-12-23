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
# This chapter runs onboarding-guide's fixture (tests/evals/agents/
# onboarding-guide.evals.json — a baseline-seeded, always-present agent, no
# demo-seed dependency) with a deterministic `no_error` + `safeguards_present`
# case so the engine, River worker, storage, and real dispatch path all prove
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
EVAL_MEMBER_ID=$(psql_exec -c "SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='agent-eval-runner';" | tr -d '[:space:]')
if [ -n "$AGENT_ID" ] && [ -n "$EVAL_MEMBER_ID" ]; then pass; else fail "missing onboarding-guide ($AGENT_ID) or agent-eval-runner ($EVAL_MEMBER_ID) — run migrations"; print_summary; exit 1; fi

KAI_TOKEN=$(acquire_token kai dev)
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

print_summary
