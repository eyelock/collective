#!/usr/bin/env bash
# 71 — Primary-skill classification: verified hint threading (ADR-0159 slice 2,
# issue #504). This is R1's (#500) resolution mechanism finally made real —
# the open design question the ADR itself flagged as the precondition for
# "skill as the unit": a multi-skill agent's dispatch is bound to ONE skill
# instead of falling back to the most-conservative-among-enabled-skills rule.
#
# Two parts, split on the same live-key limitation chapters 42/60/72 already
# document (a routed dispatch only shows up in llm_usage once the LLM call
# actually runs — the canned no-key path never calls emitLLMUsage):
#
#   Part A — keyless, always runs: GET /v1/agents/{id}/skills' classifier-safe
#   listing (id/name/description, ACL-gated), and proves an unverifiable
#   primary_skill_id never breaks the /v1/interact contract (silently ignored,
#   not a 400) — both pure API/DB checks, no live model needed.
#
#   Part B — LLM path only (ANTHROPIC_API_KEY set): seeds a REAL content_hash
#   via one real, unpinned Silver run (same trick chapter 74 Part B uses),
#   SQL-simulates a proven sweep to consent skillA's dial, leaves skillB
#   Static, then proves live that a verified hint for skillA routes
#   (routing_dial='pre_classify:classified') while no hint at all is vetoed
#   by skillB's Static setting (routed_skill_id NULL) — the exact behaviour
#   TestResolveLLM_VerifiedHintRoutesOnClassifiedSkillAlone proves at the unit
#   level, now observed through a live dispatch.
#
# Live run: `make test-e2e-73`.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 71 — Primary-skill classification (ADR-0159 slice 2) ===="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-71-XXXXXX")
trap 'rm -rf "$WORK_DIR"' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T73.0" "Registry + gateway reachable"
[ "$(http_status "$REGISTRY_URL/health")" = "200" ] && pass || { fail "registry down"; print_summary; exit 1; }
[ "$(http_status "$GATEWAY_URL/health")" = "200" ] && pass || { fail "gateway down"; print_summary; exit 1; }

step "T73.0b" "Build the collective CLI"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then pass; else fail "go build failed"; print_summary; exit 1; fi

KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')

# Deterministic re-runs.
if [ -n "$KAI_WS_ID" ]; then
  for PLUGIN_NAME in classify-hint-advisor; do
    psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id='$KAI_WS_ID');" >/dev/null
    psql_exec -c "DELETE FROM plugins WHERE name='$PLUGIN_NAME' AND workspace_id='$KAI_WS_ID';" >/dev/null
  done
  psql_exec -c "DELETE FROM agents WHERE name='classify-hint-agent' AND workspace_id='$KAI_WS_ID';" >/dev/null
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
gw_status() { # method path body
  curl -s -o /dev/null -w "%{http_code}" -X "$1" "$GATEWAY_URL$2" \
    -H "Authorization: Bearer $KAI_TOKEN" -H "Content-Type: application/json" -d "$3"
}

EVALS='{"evals":[{"id":1,"prompt":"Say hello.","expected_output":"a brief greeting","checks":[{"type":"no_error"}]}]}'
BODY_FILE="$WORK_DIR/body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Greeting rule
When greeted, reply warmly and concisely.
SKILLEOF

step "T73.1" "Kai creates an agent carrying two skills — skillA and skillB"
PLUGIN=$(cli_as kai plugin create -name "classify-hint-advisor" -description "Primary-skill classification canary")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
SKILL_A=$(cli_as kai plugin skill create -plugin "$PLUGIN_ID" -name "classify-hint-skill-a" \
  -body-file "$BODY_FILE" -frontmatter '{"description":"Handles greeting-style requests, for hint-classification testing."}')
SKILL_A_ID=$(jpath "$SKILL_A" "['id']")
assert_nonempty "$SKILL_A_ID"
gw PUT "/v1/skills/$SKILL_A_ID/evals" "{\"evals\":$EVALS}" >/dev/null
# Saved evals are a draft until made live (ADR-0186); routing proves live content.
cli_as kai plugin skill make-live -skill "$SKILL_A_ID" >/dev/null
SKILL_B=$(cli_as kai plugin skill create -plugin "$PLUGIN_ID" -name "classify-hint-skill-b" \
  -body-file "$BODY_FILE" -frontmatter '{"description":"An unrelated sibling skill, deliberately left Static."}')
SKILL_B_ID=$(jpath "$SKILL_B" "['id']")
assert_nonempty "$SKILL_B_ID"

AGENT=$(cli_as kai workspace agent create -name "classify-hint-agent" -prompt "Greeter." -response-field answer)
AGENT_ID=$(jpython "$AGENT" "d.get('agent_id') or d.get('id')")
assert_nonempty "$AGENT_ID"
cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_A_ID" >/dev/null
cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_B_ID" >/dev/null

# =============================================================================
# Part A — keyless: the classifier-safe listing endpoint + a bogus hint never
# breaks the /v1/interact contract.
# =============================================================================

step "T73.2" "GET /v1/agents/{id}/skills lists both enabled skills, id+name+description, never a body"
SUMMARIES=$(gw GET "/v1/agents/$AGENT_ID/skills")
COUNT=$(jpython "$SUMMARIES" "len(d)")
assert_eq "2" "$COUNT"
NAMES=$(jpython "$SUMMARIES" "sorted(s['name'] for s in d)")
echo "$NAMES" | grep -q "classify-hint-skill-a" && echo "$NAMES" | grep -q "classify-hint-skill-b" && pass || fail "expected both skill names in the summary, got $NAMES"
DESC_A=$(jpython "$SUMMARIES" "next(s['description'] for s in d if s['name']=='classify-hint-skill-a')")
assert_eq "Handles greeting-style requests, for hint-classification testing." "$DESC_A"

step "T73.3" "A caller with no access to the agent gets the same 404 as a nonexistent one (NFR10)"
INTRUDER_TOKEN=$(acquire_token quillfox dev 2>/dev/null || true)
if [ -n "$INTRUDER_TOKEN" ]; then
  STATUS=$(curl -s -o /dev/null -w "%{http_code}" "$GATEWAY_URL/v1/agents/$AGENT_ID/skills" -H "Authorization: Bearer $INTRUDER_TOKEN")
  assert_eq "404" "$STATUS"
else
  echo "    (quillfox fixture unavailable — skipping the cross-partner denial check)"
fi

step "T73.4" "A foreign/bogus primary_skill_id never breaks the interact contract — silently ignored, not a 400"
BOGUS=$(gw_status POST "/v1/interactions" "{\"agent_id\":\"$AGENT_ID\",\"primary_skill_id\":\"00000000-0000-0000-0000-000000000000\",\"payload\":{\"query\":\"hello\"}}")
[ "$BOGUS" != "400" ] && pass || fail "a bogus primary_skill_id must degrade silently to the conservative fallback, not 400, got $BOGUS"

# =============================================================================
# Part B — LLM path only: a real content_hash (one unpinned Silver run, same
# trick chapter 74 Part B uses) lets us SQL-simulate a proven sweep and prove
# the verified-hint routing live.
# =============================================================================

PROBE=$(gw POST "/v1/interactions" "{\"agent_id\":\"$AGENT_ID\",\"payload\":{\"query\":\"Say hello.\"}}")
HAS_MODEL=$(jpython "$PROBE" "'model' in d.get('result',{})")

if [ "$HAS_MODEL" != "True" ]; then
  echo "--- canned path (no ANTHROPIC_API_KEY): Part A wiring proven, live routing skipped ---"
  echo "    (verified-hint routing needs a real dispatch — see TestResolveLLM_VerifiedHintRoutesOnClassifiedSkillAlone for the unit-level proof)"
  print_summary
  exit 0
fi

echo "--- LLM path (ANTHROPIC_API_KEY set): proving verified-hint routing live ---"

step "T73.5" "One unpinned Silver run on skillA gives us a real content_hash"
SUB=$(gw POST "/v1/skills/$SKILL_A_ID/evals/runs?bypass=1" "$(run_body "$KAI_TOKEN" "$SKILL_A_ID" silver)")
RUN_ID=$(jpath "$SUB" "['run_id']")
assert_nonempty "$RUN_ID"
for _ in $(seq 1 40); do
  POLL=$(gw GET "/v1/skills/$SKILL_A_ID/evals/runs/$RUN_ID")
  case "$(jpath "$POLL" "['status']")" in passed|failed|error) break;; esac
  sleep 1
done
CONTENT_HASH=$(psql_exec -c "SELECT content_hash FROM skill_evals WHERE id='$RUN_ID';" | tr -d '[:space:]')
assert_nonempty "$CONTENT_HASH"

step "T73.6" "SQL-simulate a proven sweep on a cheap model + consent skillA's dial (same trick as ch74 Part B)"
psql_exec -c "UPDATE skill_evals SET status='passed', vendor='anthropic', model='claude-haiku-4-5' WHERE id='$RUN_ID';" >/dev/null
psql_exec -c "UPDATE skills SET routing_fidelity='pre_classify', routing_eval_id='$RUN_ID' WHERE id='$SKILL_A_ID';" >/dev/null
FIDELITY_A=$(psql_exec -c "SELECT routing_fidelity FROM skills WHERE id='$SKILL_A_ID';" | tr -d '[:space:]')
assert_eq "pre_classify" "$FIDELITY_A"
FIDELITY_B=$(psql_exec -c "SELECT routing_fidelity FROM skills WHERE id='$SKILL_B_ID';" | tr -d '[:space:]')
assert_eq "static" "$FIDELITY_B"

llm_usage_row_exists() { psql_count "llm_usage WHERE interaction_id='$1'"; }

step "T73.7" "No hint at all: skillB's Static setting vetoes the whole agent (slice 1's conservative rule)"
NOHINT=$(gw POST "/v1/interactions" "{\"agent_id\":\"$AGENT_ID\",\"payload\":{\"query\":\"Say hello.\"}}")
NOHINT_ID=$(jpath "$NOHINT" "['interaction_id']")
assert_nonempty "$NOHINT_ID"
poll_until 15 "1" llm_usage_row_exists "$NOHINT_ID" >/dev/null
ROUTED=$(psql_exec -c "SELECT routed_skill_id FROM llm_usage WHERE interaction_id='$NOHINT_ID';" | tr -d '[:space:]')
[ -z "$ROUTED" ] && pass || fail "expected no routing (skillB Static vetoes the agent), got routed_skill_id=$ROUTED"

step "T73.8" "A verified hint for skillA bypasses the veto and routes on skillA's own dial"
HINTED=$(gw POST "/v1/interactions" "{\"agent_id\":\"$AGENT_ID\",\"primary_skill_id\":\"$SKILL_A_ID\",\"payload\":{\"query\":\"Say hello.\"}}")
HINTED_ID=$(jpath "$HINTED" "['interaction_id']")
assert_nonempty "$HINTED_ID"
poll_until 15 "1" llm_usage_row_exists "$HINTED_ID" >/dev/null
HINTED_ROUTED=$(psql_exec -c "SELECT routed_skill_id FROM llm_usage WHERE interaction_id='$HINTED_ID';" | tr -d '[:space:]')
assert_eq "$SKILL_A_ID" "$HINTED_ROUTED"
HINTED_DIAL=$(psql_exec -c "SELECT routing_dial FROM llm_usage WHERE interaction_id='$HINTED_ID';" | tr -d '[:space:]')
assert_eq "pre_classify:classified" "$HINTED_DIAL"

print_summary
