#!/usr/bin/env bash
# 64 — Gold grade: continuous regression + drift alerting (ADR-0146, S7).
#
# Gold re-runs Silver's exact engine on a schedule against a Partner-chosen
# SET of target models, but only actually spends when a target's content hash
# has changed since its last run — a cadence tick against an unchanged skill
# writes a free 'skipped' row instead of re-proving the same answer. This
# chapter proves, unconditionally (no live model dependency):
#   - enrollment is gated on a prior passing Silver row
#   - a skill can watch several target models at once, each independently
#   - the sweep's hash-gate: unchanged content -> free skip; changed -> a
#     real run
#   - the registry's grade rollup requires EVERY enrolled target passing
#     (not just one) — the correctness fix this ADR's multi-target design
#     specifically required
#   - the spend cap skips a run and alerts, rather than silently overspending
#
# Regression's numeric threshold math (goldRegressed) is table-driven unit
# tested in the gateway; grade rollup + cap-reached alerting are proven here
# end to end against live Postgres, since neither existed before this slice.
# Part A exercises one real Silver+Gold run (mechanics); without a live LLM key
# the Silver run finishes 'failed' and Gold runs 'error', so the Silver pass Gold
# builds on is seeded by SQL.
# The grade-rollup path (Part B) is proven by direct SQL seeding, exactly like
# other chapters stage notifications/pending rows directly.
#
# Live run: `make test-e2e-64`. Requires the gateway to have GOLD_SWEEP_TOKEN
# set (tools/dev/stack.sh and mprocs.yaml both export a fixed dev value) so
# the sweep can be forced instead of waiting on the hourly PeriodicJob.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

: "${GOLD_SWEEP_TOKEN:=dev-gold-sweep-token}"

echo "=== Tutorial 64 — Gold grade (ADR-0146) ==========================="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-64-XXXXXX")
trap 'rm -rf "$WORK_DIR"; eval_dummy_key_drop' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T64.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T64.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

# Deterministic re-runs.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
COLLECTIVE_ID=$(psql_exec -c "SELECT id FROM collectives WHERE slug='c0';" | tr -d '[:space:]')
KAI_ID="00000000-0000-0000-0000-000000000001"
if [ -n "$KAI_WS_ID" ]; then
  for NAME in gold-canary gold-rollup-canary; do
    SID=$(psql_exec -c "SELECT id FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='$NAME';" | tr -d '[:space:]')
    if [ -n "$SID" ]; then
      psql_exec -c "DELETE FROM skill_gold_targets WHERE skill_id='$SID';" >/dev/null
      psql_exec -c "DELETE FROM skill_gold_enrollment WHERE skill_id='$SID';" >/dev/null
      psql_exec -c "DELETE FROM skill_evals WHERE skill_id='$SID';" >/dev/null
    fi
  done
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name IN ('gold-canary','gold-rollup-canary');" >/dev/null
  for PLUGIN_NAME in gold-advisor gold-rollup-advisor; do
    psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id='$KAI_WS_ID');" >/dev/null
    psql_exec -c "DELETE FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id='$KAI_WS_ID';" >/dev/null
  done
fi
psql_exec -c "DELETE FROM notifications WHERE collective_id='$COLLECTIVE_ID' AND recipient_id='$KAI_ID' AND notification_type IN ('skill.gold.regressed','skill.gold.cap_reached') AND created_at > now() - interval '1 hour';" >/dev/null 2>&1 || true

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
  curl -s -o /dev/null -w "%{http_code}" -X POST "$GATEWAY_URL/v1/internal/gold-sweep" \
    -H "Authorization: Bearer $GOLD_SWEEP_TOKEN"
}

# =============================================================================
# Part A — a real skill: enrollment gate, the sweep's hash-gate, mechanics.
# =============================================================================

step "T64.1" "Kai creates a plugin + a spec-valid skill"
PLUGIN=$(cli_as kai plugin create -name "gold-advisor" -description "Gold canary")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
BODY_FILE="$WORK_DIR/body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Greeting rule
When greeted, reply warmly and concisely.
SKILLEOF
SKILL=$(cli_as kai plugin skill create -plugin "$PLUGIN_ID" -name "gold-canary" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"A friendly greeter, for Gold testing."}')
SKILL_ID=$(jpath "$SKILL" "['id']")
assert_nonempty "$SKILL_ID"

step "T64.2" "Author a deterministic eval suite"
EVALS='{"evals":[{"id":1,"prompt":"Say hello.","expected_output":"a brief greeting","checks":[{"type":"no_error"}]}]}'
SAVE=$(gw PUT "/v1/skills/$SKILL_ID/evals" "{\"evals\":$EVALS}")
assert_eq "saved" "$(jpath "$SAVE" "['status']")"

step "T64.2b" "Make the suite live — Gold monitors what agents run (ADR-0186)"
assert_eq "True" "$(jpython "$(cli_as kai plugin skill make-live -skill "$SKILL_ID")" "d['changed']")"

step "T64.3" "Gold enrollment is refused before the skill has ever passed Silver"
PRECHECK=$(curl -s -o /dev/null -w "%{http_code}" -X POST \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"targets":[{"vendor":"anthropic","model":"claude-sonnet-4-6"}]}' \
  "$GATEWAY_URL/v1/skills/$SKILL_ID/gold/enroll")
assert_eq "400" "$PRECHECK"

step "T64.3b" "Enroll also refuses an empty targets array"
EMPTY=$(gw POST "/v1/skills/$SKILL_ID/gold/enroll" '{"targets":[]}')
assert_nonempty "$(jpath "$EMPTY" "['error']")"

step "T64.4" "Run Silver so Gold has a prerequisite to build on"
# A run needs a key to start (ADR-0156 §4); the stand-in goes as soon as the
# run ends, so what follows sees no collective key.
eval_dummy_key "$KAI_TOKEN"
SUB=$(gw POST "/v1/skills/$SKILL_ID/evals/runs?bypass=1" "$(run_body "$KAI_TOKEN" "$SKILL_ID" silver)")
RUN_ID=$(jpath "$SUB" "['run_id']")
assert_nonempty "$RUN_ID"

RUN_STATUS=""
for _ in $(seq 1 40); do
  POLL=$(gw GET "/v1/skills/$SKILL_ID/evals/runs/$RUN_ID")
  RUN_STATUS=$(jpath "$POLL" "['status']")
  case "$RUN_STATUS" in passed|failed|error) break;; esac
  sleep 1
done
eval_dummy_key_drop
{ [ "$RUN_STATUS" = "passed" ] || [ "$RUN_STATUS" = "failed" ] || [ "$RUN_STATUS" = "error" ]; } && pass || fail "Silver run stuck (status=$RUN_STATUS)"

# Without a live LLM key that run fails (no model call is answered), so seed the
# passing Silver row Gold builds on, as T64.9 does.
if [ "$RUN_STATUS" != "passed" ]; then
  # Evidence counts for the content it examined (ADR-0186 §5), so the seeded
  # pass carries the live version's hash.
  psql_exec -c "INSERT INTO skill_evals (skill_id, collective_id, kind, status, vendor, model, content_hash)
    SELECT '$SKILL_ID', '$COLLECTIVE_ID', 'silver', 'passed', '', '', v.content_hash
    FROM skills s JOIN skill_versions v ON v.id = s.live_version_id WHERE s.id = '$SKILL_ID';" >/dev/null
fi

step "T64.5" "Enroll in Gold with one target model"
ENROLL=$(gw POST "/v1/skills/$SKILL_ID/gold/enroll" \
  '{"targets":[{"vendor":"anthropic","model":"claude-sonnet-4-6"}],"cadence_days":90,"spend_cap_cents":500}')
assert_nonempty "$(jpath "$ENROLL" "['enrollment']['skill_id']")"

step "T64.5b" "GET /v1/skills/{id}/gold shows the enrolled target, never run"
STATUS1=$(gw GET "/v1/skills/$SKILL_ID/gold")
assert_eq "1" "$(jpython "$STATUS1" "len(d['targets'])")"
TARGET_ID=$(jpython "$STATUS1" "d['targets'][0]['id']")
assert_nonempty "$TARGET_ID"

step "T64.6" "First sweep tick: a brand-new target has never run, so it runs for real"
BEFORE_COUNT=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold'")
SWEEP_STATUS=$(sweep_now)
assert_eq "200" "$SWEEP_STATUS"
# Wait for the async River job to reach a TERMINAL status, not just for its
# row to exist — a 'running' row has no vendor/model yet (CompleteRun only
# writes them at completion) and last_content_hash isn't set until then
# either, which the next step's hash-gate depends on.
AFTER_ROW=""
for _ in $(seq 1 40); do
  AFTER_COUNT=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold'")
  if [ "$AFTER_COUNT" -gt "$BEFORE_COUNT" ]; then
    ROW=$(psql_exec -c "SELECT status,vendor,model FROM skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold' ORDER BY created_at DESC LIMIT 1;")
    case "$ROW" in *queued*|*running*) ;; *) AFTER_ROW="$ROW"; break;; esac
  fi
  sleep 1
done
assert_nonempty "$AFTER_ROW"
echo "$AFTER_ROW" | grep -q "anthropic" && pass || fail "expected the run to record vendor=anthropic, got: $AFTER_ROW"
echo "$AFTER_ROW" | grep -qv "skipped" && pass || fail "first-ever run must not be 'skipped'"

# Without a live LLM key no model call is answered, so the run is an 'error', not
# a result: no notice, no hash stamped, and the target is checked again later.
if [[ "$AFTER_ROW" == *error* ]]; then
  step "T64.6b" "A run with no answer sends no notice and does not count as a run"
  sleep 2
  OWED=$(psql_exec -c "SELECT last_content_hash = '' AND next_check_at > now() FROM skill_gold_targets WHERE id='$TARGET_ID';" | tr -d ' ')
  assert_eq "t" "$OWED"
  NOTICES=$(psql_count "notifications WHERE recipient_id='$KAI_ID' AND notification_type='skill.gold.regressed' AND created_at > now() - interval '2 minutes'")
  assert_eq "0" "$NOTICES"
  # Stamp the run's hash by hand, so the next step has a counted run to skip on.
  psql_exec -c "UPDATE skill_gold_targets SET last_content_hash = (SELECT content_hash FROM skill_evals
    WHERE skill_id='$SKILL_ID' AND kind='gold' ORDER BY created_at DESC LIMIT 1) WHERE id='$TARGET_ID';" >/dev/null
fi

step "T64.7" "Cadence-due but UNCHANGED content: the next tick costs nothing"
psql_exec -c "UPDATE skill_gold_targets SET next_check_at = now() - interval '1 minute' WHERE id='$TARGET_ID';" >/dev/null
BEFORE_GOLD_ROWS=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold'")
BEFORE_SPEND=$(psql_exec -c "SELECT count(*) FROM llm_usage WHERE skill_id='$SKILL_ID' AND eval_kind='gold';" | tr -d ' ')
SWEEP_STATUS=$(sweep_now)
assert_eq "200" "$SWEEP_STATUS"
sleep 2
AFTER_GOLD_ROWS=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold'")
assert_eq "$((BEFORE_GOLD_ROWS + 1))" "$AFTER_GOLD_ROWS"
LATEST_STATUS=$(psql_exec -c "SELECT status FROM skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold' ORDER BY created_at DESC LIMIT 1;" | tr -d ' ')
assert_eq "skipped" "$LATEST_STATUS"
AFTER_SPEND=$(psql_exec -c "SELECT count(*) FROM llm_usage WHERE skill_id='$SKILL_ID' AND eval_kind='gold';" | tr -d ' ')
assert_eq "$BEFORE_SPEND" "$AFTER_SPEND"

step "T64.8" "Cadence-due AND changed content: the next tick spends again"
EVALS2='{"evals":[{"id":1,"prompt":"Say hello warmly.","expected_output":"a brief greeting","checks":[{"type":"no_error"}]}]}'
gw PUT "/v1/skills/$SKILL_ID/evals" "{\"evals\":$EVALS2}" >/dev/null
cli_as kai plugin skill make-live -skill "$SKILL_ID" >/dev/null
psql_exec -c "UPDATE skill_gold_targets SET next_check_at = now() - interval '1 minute' WHERE id='$TARGET_ID';" >/dev/null
BEFORE_GOLD_ROWS=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold'")
sweep_now >/dev/null
NEW_STATUS=""
for _ in $(seq 1 30); do
  AFTER_GOLD_ROWS=$(psql_count "skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold'")
  if [ "$AFTER_GOLD_ROWS" -gt "$BEFORE_GOLD_ROWS" ]; then
    NEW_STATUS=$(psql_exec -c "SELECT status FROM skill_evals WHERE skill_id='$SKILL_ID' AND kind='gold' ORDER BY created_at DESC LIMIT 1;" | tr -d ' ')
    break
  fi
  sleep 1
done
[ -n "$NEW_STATUS" ] && [ "$NEW_STATUS" != "skipped" ] && pass || fail "expected a real (non-skipped) re-run after content changed, got status='$NEW_STATUS'"

# =============================================================================
# Part B — grade rollup + spend-cap alerting, by direct SQL seeding.
# Deterministic regardless of a live LLM key: proves the registry's
# all-targets-passing rollup (this ADR's key correctness fix) and the
# notification/fan-out path Gold's regression alert also uses.
# =============================================================================

step "T64.9" "A second skill, with a Silver pass seeded directly (no live run needed)"
PLUGIN2=$(cli_as kai plugin create -name "gold-rollup-advisor" -description "Gold rollup canary")
PLUGIN2_ID=$(jpath "$PLUGIN2" "['id']")
SKILL2=$(cli_as kai plugin skill create -plugin "$PLUGIN2_ID" -name "gold-rollup-canary" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"Rollup canary."}')
SKILL2_ID=$(jpath "$SKILL2" "['id']")
assert_nonempty "$SKILL2_ID"
# Evidence counts for the content it examined (ADR-0186 §5), so the seeded
# pass carries the live version's hash.
psql_exec -c "INSERT INTO skill_evals (skill_id, collective_id, kind, status, vendor, model, content_hash)
  SELECT '$SKILL2_ID', '$COLLECTIVE_ID', 'silver', 'passed', '', '', v.content_hash
  FROM skills s JOIN skill_versions v ON v.id = s.live_version_id WHERE s.id = '$SKILL2_ID';" >/dev/null

step "T64.10" "Enroll with TWO target models"
gw POST "/v1/skills/$SKILL2_ID/gold/enroll" \
  '{"targets":[{"vendor":"anthropic","model":"claude-sonnet-4-6"},{"vendor":"openai","model":"gpt-5.4"}],"cadence_days":7,"spend_cap_cents":500}' >/dev/null
STATUS2=$(gw GET "/v1/skills/$SKILL2_ID/gold")
assert_eq "2" "$(jpython "$STATUS2" "len(d['targets'])")"

step "T64.11" "One target passing, one failing → grade is NOT gold"
psql_exec -c "INSERT INTO skill_evals (skill_id, collective_id, kind, status, vendor, model, benchmark)
  VALUES ('$SKILL2_ID', '$COLLECTIVE_ID', 'gold', 'passed', 'anthropic', 'claude-sonnet-4-6',
          '{\"run_summary\":{\"with_skill\":{\"pass_rate\":0.9}}}');" >/dev/null
psql_exec -c "INSERT INTO skill_evals (skill_id, collective_id, kind, status, vendor, model, benchmark)
  VALUES ('$SKILL2_ID', '$COLLECTIVE_ID', 'gold', 'failed', 'openai', 'gpt-5.4',
          '{\"run_summary\":{\"with_skill\":{\"pass_rate\":0.3}}}');" >/dev/null
GRADE=$(jpath "$(curl -s "$REGISTRY_URL/v1/skills/$SKILL2_ID" -H "Authorization: Bearer $KAI_TOKEN")" "['grade']")
assert_eq "silver" "$GRADE"

step "T64.12" "Both targets passing → grade flips to gold"
psql_exec -c "INSERT INTO skill_evals (skill_id, collective_id, kind, status, vendor, model, benchmark)
  VALUES ('$SKILL2_ID', '$COLLECTIVE_ID', 'gold', 'passed', 'openai', 'gpt-5.4',
          '{\"run_summary\":{\"with_skill\":{\"pass_rate\":0.9}}}');" >/dev/null
GRADE2=$(jpath "$(curl -s "$REGISTRY_URL/v1/skills/$SKILL2_ID" -H "Authorization: Bearer $KAI_TOKEN")" "['grade']")
assert_eq "gold" "$GRADE2"

step "T64.13" "A removed target no longer blocks the grade"
TARGET2_ID=$(jpython "$STATUS2" "next(t['id'] for t in d['targets'] if t['vendor']=='openai')")
gw DELETE "/v1/skills/$SKILL2_ID/gold/targets/$TARGET2_ID" >/dev/null
psql_exec -c "UPDATE skill_evals SET status='failed' WHERE skill_id='$SKILL2_ID' AND kind='gold' AND vendor='openai';" >/dev/null
GRADE3=$(jpath "$(curl -s "$REGISTRY_URL/v1/skills/$SKILL2_ID" -H "Authorization: Bearer $KAI_TOKEN")" "['grade']")
assert_eq "gold" "$GRADE3"

# =============================================================================
# Part C — the spend is the enrolling member's to raise (ADR-0146 §6).
# =============================================================================

SAM_TOKEN=$(acquire_token sam dev)
as_sam() { # method path [body] -> HTTP status
  curl -s -o /dev/null -w "%{http_code}" -X "$1" "$GATEWAY_URL$2" \
    -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" ${3:+-d "$3"}
}
SAM_ID=$(psql_exec -c "SELECT id FROM partners WHERE username='sam' AND collective_id='$COLLECTIVE_ID';" | tr -d '[:space:]')

step "T64.13b" "Sam, given write access to Kai's skills, cannot raise Kai's spend"
curl -s -o /dev/null -X POST "$REGISTRY_URL/v1/workspaces/kai/members" \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" \
  -d '{"username":"sam","role_slug":"workspace.co_admin"}'
assert_eq "403" "$(as_sam POST "/v1/skills/$SKILL2_ID/gold/targets" '{"vendor":"openai","model":"gpt-5.4"}')"
assert_eq "403" "$(as_sam PATCH "/v1/skills/$SKILL2_ID/gold/enroll" '{"spend_cap_cents":900}')"
assert_eq "403" "$(as_sam PATCH "/v1/skills/$SKILL2_ID/gold/enroll" '{"cadence_days":1}')"
assert_eq "403" "$(as_sam POST "/v1/skills/$SKILL2_ID/gold/enroll" \
  '{"targets":[{"vendor":"openai","model":"gpt-5.4"}],"cadence_days":1,"spend_cap_cents":900}')"
UNCHANGED=$(gw GET "/v1/skills/$SKILL2_ID/gold")
assert_eq "7/500/1" "$(jpython "$UNCHANGED" "'%s/%s/%s' % (d['enrollment']['cadence_days'], d['enrollment']['spend_cap_cents'], len(d['targets']))")"

step "T64.13c" "Sam may pause and lower, but not resume"
assert_eq "200" "$(as_sam PATCH "/v1/skills/$SKILL2_ID/gold/enroll" '{"paused":true,"spend_cap_cents":400}')"
assert_eq "403" "$(as_sam PATCH "/v1/skills/$SKILL2_ID/gold/enroll" '{"paused":false}')"
assert_eq "200" "$(curl -s -o /dev/null -w "%{http_code}" -X PATCH "$GATEWAY_URL/v1/skills/$SKILL2_ID/gold/enroll" \
  -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d '{"paused":false,"spend_cap_cents":500}')"
psql_exec -c "DELETE FROM role_assignments WHERE partner_id='$SAM_ID' AND scope_type='workspace' AND scope_id='$KAI_WS_ID';" >/dev/null

step "T64.13d" "An enrolling member who loses write access: the sweep pauses and notifies them"
# Kai owns the workspace, so the loss is staged on the enrollment: it is moved
# to Sam, who now has no access to it.
psql_exec -c "UPDATE skill_gold_enrollment SET enrolled_by='$SAM_ID' WHERE skill_id='$SKILL2_ID';" >/dev/null
psql_exec -c "UPDATE skill_gold_targets SET next_check_at = now() - interval '1 minute', last_content_hash='stale' WHERE skill_id='$SKILL2_ID';" >/dev/null
BEFORE_LOST=$(psql_count "skill_evals WHERE skill_id='$SKILL2_ID' AND kind='gold'")
assert_eq "200" "$(sweep_now)"
sleep 2
assert_eq "$BEFORE_LOST" "$(psql_count "skill_evals WHERE skill_id='$SKILL2_ID' AND kind='gold'")"
assert_eq "t" "$(psql_exec -c "SELECT paused FROM skill_gold_enrollment WHERE skill_id='$SKILL2_ID';" | tr -d ' ')"
assert_eq "1" "$(psql_count "notifications WHERE recipient_id='$SAM_ID' AND notification_type='skill.gold.access_lost' AND created_at > now() - interval '1 minute'")"
# Without access they can still stop the checks, but cannot read the enrollment.
assert_eq '{"status":"updated"}' "$(curl -s -X PATCH "$GATEWAY_URL/v1/skills/$SKILL2_ID/gold/enroll" \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" -d '{}' | tr -d '[:space:]')"
assert_eq "200" "$(as_sam DELETE "/v1/skills/$SKILL2_ID/gold/enroll")"

# Back to Kai's own enrollment, one target, for the cap check.
gw POST "/v1/skills/$SKILL2_ID/gold/enroll" \
  '{"targets":[{"vendor":"anthropic","model":"claude-sonnet-4-6"}],"cadence_days":7,"spend_cap_cents":500}' >/dev/null
STATUS2=$(gw GET "/v1/skills/$SKILL2_ID/gold")

step "T64.14" "Spend cap: an exhausted cap skips the run and notifies, rather than overspending"
gw PATCH "/v1/skills/$SKILL2_ID/gold/enroll" '{"spend_cap_cents":0}' >/dev/null
REMAINING_TARGET=$(jpython "$STATUS2" "next(t['id'] for t in d['targets'] if t['vendor']=='anthropic')")
psql_exec -c "UPDATE skill_gold_targets SET next_check_at = now() - interval '1 minute', last_content_hash='stale' WHERE id='$REMAINING_TARGET';" >/dev/null
BEFORE_GOLD2=$(psql_count "skill_evals WHERE skill_id='$SKILL2_ID' AND kind='gold'")
sweep_now >/dev/null
sleep 2
AFTER_GOLD2=$(psql_count "skill_evals WHERE skill_id='$SKILL2_ID' AND kind='gold'")
assert_eq "$BEFORE_GOLD2" "$AFTER_GOLD2"

step "T64.15" "A skill.gold.cap_reached notification lands for the enrolling Partner"
NOTIF="f"
for _ in $(seq 1 10); do
  NOTIF=$(psql_exec -c "SELECT exists(SELECT 1 FROM notifications WHERE collective_id='$COLLECTIVE_ID' AND recipient_id='$KAI_ID' AND notification_type='skill.gold.cap_reached' AND created_at > now() - interval '2 minutes');" | tr -d ' ')
  [ "$NOTIF" = "t" ] && break
  sleep 1
done
assert_eq "t" "$NOTIF"

print_summary
