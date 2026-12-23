#!/usr/bin/env bash
# 10 — LLM-driven agents.
# The gateway calls Anthropic when ANTHROPIC_API_KEY is configured AND the
# agent has a non-empty system_prompt. Otherwise it falls back to canned
# responses (Phase 1 default).
#
# This test runs against the canned-fallback path — the default for local
# dev and CI. The LLM path is covered by gateway unit tests using httptest;
# end-to-end LLM testing is opt-in via `ANTHROPIC_API_KEY=… make test-e2e-10`
# and costs real tokens.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 10 — LLM-Driven Agents  ================================"

KAI_ID="00000000-0000-0000-0000-000000000001"
JOKE_ID="10000000-0000-0000-0000-000000000001"
SECRET_ID="10000000-0000-0000-0000-000000000002"

KAI_TOKEN=$(acquire_token kai dev)

# ---------------------------------------------------------------------------
# 10A — Registry now exposes the agent's LLM behaviour

step "T10.1" "Registry /v1/agents/{id}/access includes system_prompt"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/access")
PROMPT=$(jpath "$RESP" "['agent']['system_prompt']")
[ -n "$PROMPT" ] && echo "$PROMPT" | grep -qi "joke" && pass || fail "system_prompt missing or wrong: $PROMPT"

step "T10.2" "  …and response_field is 'joke' for the joke agent"
FIELD=$(jpath "$RESP" "['agent']['response_field']")
assert_eq "joke" "$FIELD"

step "T10.3" "  …response_field is 'secret' for the secret agent"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$SECRET_ID/access")
FIELD=$(jpath "$RESP" "['agent']['response_field']")
assert_eq "secret" "$FIELD"

# ---------------------------------------------------------------------------
# 10B — Canned-fallback path (no API key) still produces a valid response

# Determine whether the gateway has an LLM key configured. We can't read its
# env directly, but the absence of `model`/`tokens` in the result tells us
# we're on the canned path.
RESP=$(curl -s -X POST "$GATEWAY_URL/v1/interactions" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"payload\":{\"query\":\"make me laugh\"}}")
HAS_MODEL=$(jpython "$RESP" "'model' in d.get('result',{})")

if [ "$HAS_MODEL" = "False" ]; then
  echo "--- canned path detected (no ANTHROPIC_API_KEY) ---"

  step "T10.4" "Canned path: joke agent returns 200 with joke field"
  assert_eq "ok" "$(jpath "$RESP" "['status']")"
  step "T10.5" "  …result.joke is non-empty"
  JOKE=$(jpath "$RESP" "['result']['joke']")
  assert_nonempty "$JOKE"
  step "T10.6" "  …result does NOT include tokens (canned)"
  HAS_TOKENS=$(jpython "$RESP" "'tokens' in d.get('result',{})")
  assert_eq "False" "$HAS_TOKENS"
  step "T10.7" "  …safeguards wrap canned responses too (T9 contract holds)"
  HAS_SAFEGUARDS=$(jpython "$RESP" "'safeguards' in d")
  assert_eq "True" "$HAS_SAFEGUARDS"
else
  echo "--- LLM path detected (ANTHROPIC_API_KEY is set) ---"

  step "T10.4" "LLM path: joke agent returns 200"
  assert_eq "ok" "$(jpath "$RESP" "['status']")"
  step "T10.5" "  …result.joke is non-empty (LLM-generated)"
  JOKE=$(jpath "$RESP" "['result']['joke']")
  assert_nonempty "$JOKE"
  step "T10.6" "  …result includes a model identifier"
  MODEL=$(jpath "$RESP" "['result']['model']")
  echo "$MODEL" | grep -qi "claude" && pass || fail "model = $MODEL"
  step "T10.7" "  …token usage breakdown present"
  IN=$(jpython "$RESP" "d['result']['tokens']['input_tokens']")
  OUT=$(jpython "$RESP" "d['result']['tokens']['output_tokens']")
  TOTAL=$(jpython "$RESP" "d['result']['tokens']['total_tokens']")
  [ "$IN" -gt "0" ] && [ "$OUT" -gt "0" ] && [ "$TOTAL" = "$((IN + OUT))" ] && pass || fail "in=$IN out=$OUT total=$TOTAL"
  step "T10.8" "  …safeguards still wrap LLM responses (T9 contract holds for both paths)"
  HAS_SAFEGUARDS=$(jpython "$RESP" "'safeguards' in d")
  assert_eq "True" "$HAS_SAFEGUARGS"
fi

# ---------------------------------------------------------------------------
# 10C — Behaviour invariants (hold on both paths)

step "T10.9" "Probe path is unchanged — still returns can_handle structure"
PROBE=$(curl -s -X POST "$GATEWAY_URL/v1/interactions" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"probe\",\"payload\":{\"query\":\"joke\"}}")
HAS_CAN_HANDLE=$(jpython "$PROBE" "'can_handle' in d.get('result',{})")
assert_eq "True" "$HAS_CAN_HANDLE"

step "T10.10" "Probe path does NOT include LLM tokens"
HAS_TOKENS=$(jpython "$PROBE" "'tokens' in d.get('result',{})")
assert_eq "False" "$HAS_TOKENS"

print_summary
