#!/usr/bin/env bash
# 63 — Trigger-evals + description optimization (ADR-0142, S4).
#
# Exercises the third Silver gate: does this skill's description get picked when
# presented alongside synthetic decoys? Also covers the free preflight
# (skillspec.Advise before queuing a Silver run) and the improve-description
# endpoint.
#
# Deterministic path (no ANTHROPIC_API_KEY required):
#   - Preflight fires on a generic description (skillspec.Advise catches it) and
#     returns preflight_hints rather than queuing a job.
#   - Bypass (?bypass=1) skips the gate and queues the run normally.
#   - The Silver run uses a `no_error` check — same deterministic path as ch62.
#   - When there is no API key every model call fails, so the run finishes
#     'failed'. The trigger-leg generates no decoys and reports no trigger
#     section unless the skill has siblings.
#
# Improve-description (T63.7) requires ANTHROPIC_API_KEY and is skipped in CI
# without one.
#
# Live run: `make test-e2e-63`.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 63 — Trigger-evals + description optimization (ADR-0142) =="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-63-XXXXXX")
trap 'rm -rf "$WORK_DIR"; eval_dummy_key_drop' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T63.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T63.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

# Deterministic re-runs.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
if [ -n "$KAI_WS_ID" ]; then
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='trigger-canary';" >/dev/null
  psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='trigger-advisor' AND workspace_id='$KAI_WS_ID');" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name='trigger-advisor' AND workspace_id='$KAI_WS_ID';" >/dev/null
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

# ---- Create a skill with a GENERIC description (triggers preflight) ----------
step "T63.1" "Kai creates a plugin + a skill with a generic description"
PLUGIN=$(cli_as kai plugin create -name "trigger-advisor" -description "Trigger canary")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
BODY_FILE="$WORK_DIR/body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Greeting rule
When greeted, reply warmly and concisely.
SKILLEOF
# Intentionally generic description — should fire skillspec.Advise warning.
SKILL=$(cli_as kai plugin skill create -plugin "$PLUGIN_ID" -name "trigger-canary" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"A helpful skill for greetings."}')
SKILL_ID=$(jpath "$SKILL" "['id']")
assert_nonempty "$SKILL_ID"

# ---- Author the eval suite --------------------------------------------------
step "T63.2" "PUT /v1/skills/{id}/evals — save a deterministic eval suite"
EVALS='{"evals":[{"id":1,"prompt":"Say hello.","expected_output":"a brief greeting","checks":[{"type":"no_error"}]}]}'
SAVE=$(gw PUT "/v1/skills/$SKILL_ID/evals" "{\"evals\":$EVALS}")
assert_eq "saved" "$(jpath "$SAVE" "['status']")"

# ---- Preflight fires on weak description ------------------------------------
step "T63.3" "POST …/runs (tier=silver) fires preflight — returns preflight_hints, no run queued"
PRE=$(gw POST "/v1/skills/$SKILL_ID/evals/runs" '{"tier":"silver"}')
HINTS=$(jpython "$PRE" "str(d.get('preflight_hints', []))")
if [ "$HINTS" = "[]" ] || [ -z "$HINTS" ]; then
  fail "expected preflight_hints for a generic description, got: $PRE"
else
  pass
fi
# Confirm no run was inserted (the preflight returned early).
RUN_COUNT=$(psql_exec -c "SELECT count(*) FROM skill_evals WHERE skill_id='$SKILL_ID' AND kind='silver';" | tr -d '[:space:]')
assert_eq "0" "$RUN_COUNT"

# ---- Bypass skips the preflight and queues the run --------------------------
step "T63.4" "POST …/runs?bypass=1 (tier=silver) skips preflight and queues a run (202)"
SUB=$(gw POST "/v1/skills/$SKILL_ID/evals/runs?bypass=1" "$(run_body "$KAI_TOKEN" "$SKILL_ID" silver)")
RUN_ID=$(jpath "$SUB" "['run_id']")
assert_nonempty "$RUN_ID"
assert_eq "queued" "$(jpath "$SUB" "['status']")"

step "T63.5" "Poll the run to a terminal status"
RUN_STATUS=""
for _ in $(seq 1 40); do
  POLL=$(gw GET "/v1/skills/$SKILL_ID/evals/runs/$RUN_ID")
  RUN_STATUS=$(jpath "$POLL" "['status']")
  case "$RUN_STATUS" in passed|failed|error) break;; esac
  sleep 1
done
[ "$RUN_STATUS" = "passed" ] || [ "$RUN_STATUS" = "failed" ] && pass || fail "run stuck (status=$RUN_STATUS)"

step "T63.6" "Benchmark carries run_summary; trigger section present or absent (CI: absent)"
assert_nonempty "$(jpython "$POLL" "str(d['benchmark']['run_summary']['with_skill']['pass_rate'])")"
# Trigger is null in CI (no LLM → decoy generation skipped); if present, check shape.
TRIGGER_PRESENT=$(jpython "$POLL" "str('trigger' in d.get('benchmark', {}) and d['benchmark']['trigger'] is not None)")
if [ "$TRIGGER_PRESENT" = "True" ]; then
  assert_nonempty "$(jpython "$POLL" "str(d['benchmark']['trigger']['score'])")"
  echo "  (trigger section present — running with LLM)"
else
  echo "  (trigger section absent — CI without ANTHROPIC_API_KEY, gate skipped)"
fi
pass

# ---- Fix the description and run Silver cleanly (no preflight) --------------
step "T63.6b" "Skill with a good description passes preflight and queues directly"
# Patch the description to something specific with a when-clause.
GOOD_FM='{"description":"Use this skill when a user sends a greeting — replies warmly and concisely."}'
psql_exec -c "UPDATE skills SET frontmatter='$GOOD_FM'::jsonb WHERE id='$SKILL_ID';" >/dev/null
SUB2=$(gw POST "/v1/skills/$SKILL_ID/evals/runs" "$(run_body "$KAI_TOKEN" "$SKILL_ID" silver)")
RUN2_STATUS=$(jpath "$SUB2" "['status']")
HINTS2=$(jpython "$SUB2" "str(d.get('preflight_hints', []))")
if [ "$HINTS2" != "[]" ] && [ -n "$HINTS2" ]; then
  fail "good description should pass preflight, got hints: $HINTS2"
elif [ "$RUN2_STATUS" = "queued" ]; then
  pass
else
  fail "expected 'queued', got $SUB2"
fi

# ---- Improve description endpoint -------------------------------------------
if [ -n "${ANTHROPIC_API_KEY:-}" ]; then
  step "T63.7" "POST /description/improve returns ranked candidate descriptions"
  IMPROVE=$(gw POST "/v1/skills/$SKILL_ID/description/improve")
  CAND_COUNT=$(jpython "$IMPROVE" "str(len(d.get('candidates', [])))")
  if [ "$CAND_COUNT" = "0" ] || [ -z "$CAND_COUNT" ]; then
    fail "expected at least one candidate, got: $IMPROVE"
  else
    # First candidate should have a description and a trigger score.
    assert_nonempty "$(jpython "$IMPROVE" "d['candidates'][0]['description']")"
    pass
  fi
else
  echo "  T63.7 SKIPPED — ANTHROPIC_API_KEY not set; improve-description requires a live model"
fi

print_summary
