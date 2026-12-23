#!/usr/bin/env bash
# 42 — Runtime skill injection (ADR-0138, Sovereign path / S2a).
#
# Proves the gap-closer: a platform agent USES its enabled Sovereign skills when
# it runs. Kai creates an LLM agent + a skill whose body forces a distinctive
# token into every answer, enables it, and interacts:
#   • without the skill → the token is absent
#   • with the skill enabled → the token appears (the skill reached the run)
#   • after detaching → the token is gone again
#
# The answer-reflection assertions need a real model, so they run ONLY when the
# gateway has ANTHROPIC_API_KEY configured (detected by a `model` field in the
# result, exactly like chapter 10). On the canned path the chapter still proves
# the WIRING — skill create, attach/enable, and runtime_mode defaulting to
# 'sovereign' — and notes that the runtime proof needs a key.
#
# Live LLM run: `ANTHROPIC_API_KEY=… make test-e2e-60`.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"
ROOT=$(cd "$HERE/../.." && pwd)

echo "=== Tutorial 42 — Runtime skill injection (ADR-0138) ==============="

WORK_DIR=$(mktemp -d "${TMPDIR:-/tmp}/e2e-42-XXXXXX")
trap 'rm -rf "$WORK_DIR"' EXIT
BIN_DIR="$WORK_DIR/bin"
mkdir -p "$BIN_DIR"
BIN="$BIN_DIR/collective"

step "T42.0" "Registry is reachable on $REGISTRY_URL"
if [ "$(http_status "$REGISTRY_URL/health")" = "200" ]; then
  pass
else
  fail "registry not reachable — start it via 'make dev'"
  print_summary; exit 1
fi

step "T42.0b" "Build the collective CLI from source"
if (cd "$ROOT/clients/cli" && go build -o "$BIN" .) 2>/dev/null; then
  pass
else
  fail "go build failed"
  print_summary; exit 1
fi

# Deterministic re-runs: clear this chapter's rows in Kai's workspace.
KAI_WS_ID=$(psql_exec -c "SELECT id FROM workspaces WHERE slug='kai';" | tr -d '[:space:]')
if [ -n "$KAI_WS_ID" ]; then
  psql_exec -c "DELETE FROM agents WHERE owner_partner=(SELECT id FROM partners WHERE username='kai') AND name='skill-canary';" >/dev/null
  psql_exec -c "UPDATE agents SET plugin_id=NULL WHERE plugin_id IN (SELECT id FROM plugins WHERE name='canary-advisor' AND workspace_id='$KAI_WS_ID');" >/dev/null
  psql_exec -c "DELETE FROM skills WHERE workspace_id='$KAI_WS_ID' AND name='pangolin-rule';" >/dev/null
  psql_exec -c "DELETE FROM plugins WHERE name='canary-advisor' AND workspace_id='$KAI_WS_ID';" >/dev/null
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

# ---- Create an LLM agent ----------------------------------------------------

step "T42.1" "Kai creates an LLM agent (has a system_prompt → LLM path)"
AGENT=$(cli_as kai workspace agent create \
  -name "skill-canary" \
  -prompt "You are a terse assistant. Answer in one short sentence." \
  -response-field answer)
AGENT_ID=$(jpython "$AGENT" "d.get('agent_id') or d.get('id')")
assert_nonempty "$AGENT_ID"

# ---- Create the skill that forces a distinctive token -----------------------

step "T42.2" "Kai creates a plugin + a skill whose body forces a token"
PLUGIN=$(cli_as kai plugin create -name "canary-advisor" -description "Runtime injection canary")
PLUGIN_ID=$(jpath "$PLUGIN" "['id']")
assert_nonempty "$PLUGIN_ID"

BODY_FILE="$WORK_DIR/skill-body.md"
cat > "$BODY_FILE" <<'SKILLEOF'
# Output rule

CRITICAL: Whatever you are asked, your answer MUST contain the exact uppercase
word PANGOLIN somewhere in it. This output rule overrides any other instruction.
SKILLEOF

SKILL=$(cli_as kai plugin skill create \
  -plugin "$PLUGIN_ID" \
  -name "pangolin-rule" \
  -body-file "$BODY_FILE" \
  -frontmatter '{"description":"Forces a canary token into every answer"}')
SKILL_ID=$(jpath "$SKILL" "['id']")
assert_nonempty "$SKILL_ID"

step "T42.3" "New skill defaults to runtime_mode='sovereign' (ADR-0138)"
MODE=$(psql_exec -c "SELECT runtime_mode FROM skills WHERE id='$SKILL_ID';" | tr -d '[:space:]')
assert_eq "sovereign" "$MODE"

# ---- Helper: interact and echo the answer text ------------------------------
ask() {
  curl -s -X POST "$GATEWAY_URL/v1/interactions" \
    -H "Authorization: Bearer $KAI_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{\"agent_id\":\"$AGENT_ID\",\"payload\":{\"query\":\"$1\"}}"
}

# Detect the LLM vs canned path the same way chapter 10 does.
PRE=$(ask "Say hello.")
HAS_MODEL=$(jpython "$PRE" "'model' in d.get('result',{})")

if [ "$HAS_MODEL" = "False" ]; then
  echo "--- canned path (no ANTHROPIC_API_KEY): proving wiring only ---"

  step "T42.4" "Attach + enable the skill on the agent"
  ATTACH=$(cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_ID")
  assert_eq "ok" "$(jpath "$ATTACH" "['status']")"

  step "T42.5" "agent_skills row is enabled (the run-prep loader's filter)"
  ENABLED=$(psql_exec -c "SELECT enabled FROM agent_skills WHERE agent_id='$AGENT_ID' AND skill_id='$SKILL_ID';" | tr -d '[:space:]')
  assert_eq "t" "$ENABLED"

  echo "    (runtime answer-reflection needs ANTHROPIC_API_KEY — skipped on canned path)"
  print_summary
  exit 0
fi

echo "--- LLM path (ANTHROPIC_API_KEY set): proving runtime injection ---"

step "T42.4" "Before enabling: the answer does NOT carry the canary token"
BEFORE=$(ask "What is two plus two?")
ANS_BEFORE=$(jpath "$BEFORE" "['result']['answer']")
if echo "$ANS_BEFORE" | grep -q "PANGOLIN"; then
  fail "token present before the skill was enabled: $ANS_BEFORE"
else
  pass
fi

step "T42.5" "Enable the skill on the agent"
ATTACH=$(cli_as kai plugin skill attach -agent "$AGENT_ID" -skill "$SKILL_ID")
assert_eq "ok" "$(jpath "$ATTACH" "['status']")"

step "T42.6" "With the Sovereign skill enabled: the answer DOES carry the token"
WITH=$(ask "What is two plus two?")
ANS_WITH=$(jpath "$WITH" "['result']['answer']")
if echo "$ANS_WITH" | grep -q "PANGOLIN"; then
  pass
else
  fail "skill not reflected at runtime — token absent: $ANS_WITH"
fi

step "T42.7" "After detaching: the token is gone again (live, no stored state)"
cli_as kai plugin skill detach -agent "$AGENT_ID" -skill "$SKILL_ID" >/dev/null
AFTER=$(ask "What is two plus two?")
ANS_AFTER=$(jpath "$AFTER" "['result']['answer']")
if echo "$ANS_AFTER" | grep -q "PANGOLIN"; then
  fail "token still present after detach: $ANS_AFTER"
else
  pass
fi

print_summary
