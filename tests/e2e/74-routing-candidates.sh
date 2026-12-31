#!/usr/bin/env bash
# 72 — Routing candidates: hot-skill detection, sweep consent, dial consent,
# staleness re-suggest (ADR-0159 §3-§5, issue #503).
#
# Policy settled on the #443 thread: the trigger EMITS A CANDIDATE, never a
# run — human acceptance of the suggestion is the spend authorization. This
# chapter proves the whole loop keylessly/deterministically:
#
#   Part A — the §3 trigger + §5 sweep-accept, by seeding llm_usage volume
#   directly (no live model needed to prove volume/cost math or the
#   accept-sweep enqueue/cap-gate mechanics — the actual Silver run engine
#   underneath is already proven end to end by chapters 62/64).
#
#   Part B — the §4 dial-accept + staleness reversion, by seeding a REAL
#   content_hash (via one real, unpinned Silver run — same trick chapter
#   64's Part B uses for Gold's rollup) then SQL-editing that row to
#   simulate "a sweep proved this cheaper model" — R1's own derivation
#   (deriveRoutingTargets, already unit-tested) does the rest. This sidesteps
#   the same live-LLM-key limitation chapters 60/64 already document: a
#   PINNED run (Gold always pins; a routing sweep run always pins) cannot
#   deterministically prove a specific model in keyless CI.
#
# Live run: `make test-e2e-74`. Requires ROUTING_CANDIDATE_SWEEP_TOKEN set
# (tools/dev/stack.sh and mprocs.yaml both export a fixed dev value) so the
# detection tick can be forced instead of waiting on the hourly PeriodicJob.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

: "${ROUTING_CANDIDATE_SWEEP_TOKEN:=dev-routing-sweep-token}"

echo "=== Tutorial 72 — Routing candidates (ADR-0159 §3-§5) =============="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-72-XXXXXX")
trap 'rm -rf "$WORK_DIR"; eval_dummy_key_drop' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T74.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T74.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
COLLECTIVE_ID=$(psql_exec -c "SELECT id FROM collectives WHERE slug='c0';" | tr -d '[:space:]')

# Deterministic re-runs.
if [ -n "$KAI_WS_ID" ]; then
  for NAME in routing-hot-canary routing-dial-canary; do
    SID=$(psql_exec -c "SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='$NAME';" | tr -d '[:space:]')
    if [ -n "$SID" ]; then
      psql_exec -c "DELETE FROM skill_routing_candidates WHERE skill_id='$SID';" >/dev/null
      psql_exec -c "DELETE FROM llm_usage WHERE skill_id='$SID' OR agent_id IN (SELECT id FROM agents WHERE plugin_id IN (SELECT id FROM plugins WHERE workspace_id='$KAI_WS_ID' AND name IN ('routing-hot-advisor','routing-dial-advisor')));" >/dev/null
      psql_exec -c "DELETE FROM skill_evals WHERE skill_id='$SID';" >/dev/null
    fi
  done
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name IN ('routing-hot-canary','routing-dial-canary');" >/dev/null
  for PLUGIN_NAME in routing-hot-advisor routing-dial-advisor; do
    psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id='$KAI_WS_ID');" >/dev/null
    psql_exec -c "DELETE FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id='$KAI_WS_ID';" >/dev/null
  done
fi
psql_exec -c "UPDATE collective_eval_settings SET routing_sweep_bearer='collective' WHERE collective_id='$COLLECTIVE_ID';" >/dev/null 2>&1 || true
psql_exec -c "INSERT INTO collective_eval_settings (collective_id, routing_sweep_bearer) VALUES ('$COLLECTIVE_ID','collective') ON CONFLICT (collective_id) DO UPDATE SET routing_sweep_bearer='collective';" >/dev/null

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

sweep_now() {
  curl -s -o /dev/null -w "%{http_code}" -X POST "$GATEWAY_URL/v1/internal/routing-candidate-sweep" \
    -H "Authorization: Bearer $ROUTING_CANDIDATE_SWEEP_TOKEN"
}

EVALS='{"evals":[{"id":1,"prompt":"Say hello.","expected_output":"a brief greeting","checks":[{"type":"no_error"}]}]}'
BODY_FILE="$WORK_DIR/body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Greeting rule
When greeted, reply warmly and concisely.
SKILLEOF

# =============================================================================
# Part A — the §3 trigger + §5 sweep-accept (seeded volume, no live run needed
# for the volume/trigger math or the accept-sweep enqueue/cap mechanics).
# =============================================================================

step "T74.1" "Kai creates a plugin + skill, with an agent carrying it"
PLUGIN=$(cli_as kai plugin create -name "routing-hot-advisor" -description "Routing candidate canary")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
SKILL=$(cli_as kai plugin skill create -plugin "$PLUGIN_ID" -name "routing-hot-canary" \
  -body-file "$BODY_FILE" -frontmatter '{"description":"A friendly greeter, for routing-candidate testing."}')
SKILL_ID=$(jpath "$SKILL" "['id']")
assert_nonempty "$SKILL_ID"
SAVE=$(gw PUT "/v1/skills/$SKILL_ID/evals" "{\"evals\":$EVALS}")
assert_eq "saved" "$(jpath "$SAVE" "['status']")"
# Saved evals are a draft until made live (ADR-0186); candidates are live skills' suites.
cli_as kai plugin skill make-live -skill "$SKILL_ID" >/dev/null

AGENT=$(cli_as kai workspace agent create -name "routing-hot-agent" -prompt "Greeter." -response-field answer)
AGENT_ID=$(jpython "$AGENT" "d.get('agent_id') or d.get('id')")
assert_nonempty "$AGENT_ID"
ATTACH=$(cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_ID")
assert_eq "ok" "$(jpath "$ATTACH" "['status']")"

step "T74.2" "Seed 30d serving volume on an expensive model — the skill is 'hot'"
for i in 1 2 3 4 5; do
  psql_exec -c "INSERT INTO llm_usage (outbox_id, collective_id, source, vendor, model, computed_cost, occurred_at, agent_id)
    VALUES (gen_random_uuid(), '$COLLECTIVE_ID', 'gateway', 'anthropic', 'claude-opus-4-8', 100.00, now() - interval '1 day', '$AGENT_ID');" >/dev/null
done

step "T74.3" "Force the detection tick"
SWEPT=$(sweep_now)
assert_eq "200" "$SWEPT"

step "T74.4" "The candidate is live and 'suggested' with the projected saving"
CAND=$(gw GET "/v1/skills/$SKILL_ID/routing-candidate")
assert_eq "suggested" "$(jpath "$CAND" "['status']")"
assert_eq "5" "$(jpath "$CAND" "['window_calls']")"
SAVING=$(jpython "$CAND" "d['projected_monthly_saving']")
python3 -c "import sys; sys.exit(0 if float('$SAVING') > 0 else 1)" && pass || fail "expected a positive projected saving, got $SAVING"
NMODELS=$(jpython "$CAND" "len(d.get('candidate_models', []))")
[ "$NMODELS" -gt 0 ] && pass || fail "expected at least one cheaper candidate model, got $NMODELS"

step "T74.5" "A re-run detection tick doesn't re-nag (status stays 'suggested', no duplicate row)"
sweep_now >/dev/null
CAND2=$(gw GET "/v1/skills/$SKILL_ID/routing-candidate")
assert_eq "suggested" "$(jpath "$CAND2" "['status']")"
ROWCOUNT=$(psql_count "skill_routing_candidates WHERE skill_id='$SKILL_ID'")
assert_eq "1" "$ROWCOUNT"

step "T74.6" "Accept-sweep enqueues one Silver run per candidate model, gated on §5's cost-bearer accept"
BEFORE_RUNS=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='silver'")
ACCEPT=$(gw POST "/v1/skills/$SKILL_ID/routing-candidate/accept-sweep")
assert_eq "sweeping" "$(jpath "$ACCEPT" "['status']")"
AFTER_RUNS=""
for _ in $(seq 1 20); do
  AFTER_RUNS=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='silver'")
  [ "$AFTER_RUNS" -gt "$BEFORE_RUNS" ] && break
  sleep 1
done
[ "$AFTER_RUNS" -gt "$BEFORE_RUNS" ] && pass || fail "expected at least one new Silver run row enqueued by the accept (before=$BEFORE_RUNS after=$AFTER_RUNS)"

step "T74.7" "Sweep spend cap: a quote over the collective's per-candidate cap is refused"
CAP_ID=$(psql_exec -c "SELECT id FROM skill_routing_candidates WHERE skill_id='$SKILL_ID';" | tr -d '[:space:]')
psql_exec -c "UPDATE skill_routing_candidates SET status='suggested', sweep_started_at=NULL WHERE id='$CAP_ID';" >/dev/null
psql_exec -c "INSERT INTO collective_eval_settings (collective_id, routing_sweep_bearer, routing_sweep_cap_cents) VALUES ('$COLLECTIVE_ID','collective',1) ON CONFLICT (collective_id) DO UPDATE SET routing_sweep_cap_cents=1;" >/dev/null
OVERCAP=$(curl -s -o /dev/null -w "%{http_code}" -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  "$GATEWAY_URL/v1/skills/$SKILL_ID/routing-candidate/accept-sweep")
assert_eq "409" "$OVERCAP"
psql_exec -c "UPDATE collective_eval_settings SET routing_sweep_cap_cents=500 WHERE collective_id='$COLLECTIVE_ID';" >/dev/null

# =============================================================================
# Part B — §4 dial-accept + staleness reversion. A real (unpinned) Silver run
# gives us a REAL content_hash to seed a "sweep already proved this" row
# against (chapter 64's Part B trick) — proving the consent write + the
# staleness reversion write deterministically, independent of a live model
# ever actually proving a SPECIFIC candidate (which needs a real key, exactly
# chapters 60/64's documented limitation for any PINNED run).
# =============================================================================

step "T74.8" "A second skill, with a real content_hash from one unpinned Silver run"
PLUGIN2=$(cli_as kai plugin create -name "routing-dial-advisor" -description "Routing dial canary")
PLUGIN2_ID=$(jpath "$PLUGIN2" "['id']")
SKILL2=$(cli_as kai plugin skill create -plugin "$PLUGIN2_ID" -name "routing-dial-canary" \
  -body-file "$BODY_FILE" -frontmatter '{"description":"Dial canary."}')
SKILL2_ID=$(jpath "$SKILL2" "['id']")
assert_nonempty "$SKILL2_ID"
# Attach it to an agent: the sweep only considers skills some agent has
# enabled, so an unattached skill's accepted dial is never re-checked.
AGENT2=$(cli_as kai workspace agent create -name "routing-dial-agent" -prompt "Greeter." -response-field answer)
AGENT2_ID=$(jpython "$AGENT2" "d.get('agent_id') or d.get('id')")
assert_nonempty "$AGENT2_ID"
ATTACH2=$(cli_as kai plugin skill attach -agent "$AGENT2_ID" -skill "$SKILL2_ID")
assert_eq "ok" "$(jpath "$ATTACH2" "['status']")"
gw PUT "/v1/skills/$SKILL2_ID/evals" "{\"evals\":$EVALS}" >/dev/null
cli_as kai plugin skill make-live -skill "$SKILL2_ID" >/dev/null

# A run needs a key to start (ADR-0156 §4); the stand-in goes as soon as the
# run ends, so what follows sees no collective key.
eval_dummy_key "$KAI_TOKEN"
SUB=$(gw POST "/v1/skills/$SKILL2_ID/evals/runs?bypass=1" "$(run_body "$KAI_TOKEN" "$SKILL2_ID" silver)")
RUN_ID=$(jpath "$SUB" "['run_id']")
assert_nonempty "$RUN_ID"
for _ in $(seq 1 40); do
  POLL=$(gw GET "/v1/skills/$SKILL2_ID/evals/runs/$RUN_ID")
  case "$(jpath "$POLL" "['status']")" in passed|failed|error) break;; esac
  sleep 1
done
eval_dummy_key_drop
CONTENT_HASH=$(psql_exec -c "SELECT content_hash FROM skill_evals WHERE id='$RUN_ID';" | tr -d '[:space:]')
assert_nonempty "$CONTENT_HASH"

step "T74.9" "SQL-simulate the sweep having proved a cheap model (same trick as chapter 64 Part B)"
psql_exec -c "UPDATE skill_evals SET status='passed', vendor='anthropic', model='claude-haiku-4-5' WHERE id='$RUN_ID';" >/dev/null
psql_exec -c "INSERT INTO skill_routing_candidates
    (skill_id, collective_id, status, proven_eval_id, proven_vendor, proven_model, candidate_models)
  VALUES ('$SKILL2_ID', '$COLLECTIVE_ID', 'proven', '$RUN_ID', 'anthropic', 'claude-haiku-4-5', '[]');" >/dev/null

step "T74.10" "Accept-dial flips routing_fidelity + records consent (§4)"
DIAL=$(gw POST "/v1/skills/$SKILL2_ID/routing-candidate/accept-dial")
assert_eq "accepted" "$(jpath "$DIAL" "['status']")"
FIDELITY=$(psql_exec -c "SELECT routing_fidelity FROM skills WHERE id='$SKILL2_ID';" | tr -d '[:space:]')
assert_eq "pre_classify" "$FIDELITY"
ACCEPTED_EVAL=$(psql_exec -c "SELECT routing_eval_id FROM skills WHERE id='$SKILL2_ID';" | tr -d '[:space:]')
assert_eq "$RUN_ID" "$ACCEPTED_EVAL"

step "T74.11" "Making an edit live invalidates the proof (content_hash changes) — the sweep tick makes it VISIBLE"
gw PUT "/v1/skills/$SKILL2_ID/evals" '{"evals":{"evals":[{"id":1,"prompt":"Say hello differently.","checks":[{"type":"no_error"}]}]}}' >/dev/null
# An unpublished edit leaves the proof standing; making it live is what moves the hash (ADR-0186).
cli_as kai plugin skill make-live -skill "$SKILL2_ID" >/dev/null
sweep_now >/dev/null
STALE_FIDELITY=""
for _ in $(seq 1 20); do
  STALE_FIDELITY=$(psql_exec -c "SELECT routing_fidelity FROM skills WHERE id='$SKILL2_ID';" | tr -d '[:space:]')
  [ "$STALE_FIDELITY" = "static" ] && break
  sleep 1
done
assert_eq "static" "$STALE_FIDELITY"
STALE_STATUS=$(gw GET "/v1/skills/$SKILL2_ID/routing-candidate")
assert_eq "stale" "$(jpath "$STALE_STATUS" "['status']")"
STALE_CONSENT=$(psql_exec -c "SELECT routing_eval_id FROM skills WHERE id='$SKILL2_ID';" | tr -d '[:space:]')
[ -z "$STALE_CONSENT" ] && pass || fail "expected the consent columns cleared on reversion, got routing_eval_id=$STALE_CONSENT"

step "T74.12" "Dismiss records a cool-off"
DISMISS=$(gw POST "/v1/skills/$SKILL_ID/routing-candidate/dismiss")
assert_eq "dismissed" "$(jpath "$DISMISS" "['status']")"
assert_nonempty "$(jpath "$DISMISS" "['cool_off_until']")"

print_summary
