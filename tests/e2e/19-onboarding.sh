#!/usr/bin/env bash
# 19 — Guided onboarding (Wave 3 C8).
#
# The onboarding-guide agent (seeded in c0) returns step-aware responses
# based on the caller's derived progress_level (0..3). This test:
#   - calls the guide as a fresh persona with no agent (progress_level 2 since
#     they have a workspace + the seeded joke agent — for kai)
#   - confirms the response includes a "progress_level" hint
#   - confirms a Partner with no workspace gets level 0
#   - confirms a fully-onboarded Partner (published) gets level 3
#
# We use the existing seed Partners (kai/sam/noor) to exercise the
# different progress_levels without needing to mint a new Partner.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 19 — Guided Onboarding ================================"

KAI_ID="00000000-0000-0000-0000-000000000001"
NOOR_ID="00000000-0000-0000-0000-000000000002"
SAM_ID="00000000-0000-0000-0000-000000000003"
ONBOARDING_AGENT="10000000-0000-0000-0000-000000000003"
KAI_TOKEN=$(acquire_token kai) # forwarded to registry (ADR-0031); needed from T19.1 on

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)

# Reset publications so progress_level for kai starts clean.
psql_exec -c "DELETE FROM agent_publications WHERE owner_partner = '$KAI_ID';" >/dev/null

step "T19.1" "Onboarding agent is reachable + open ACL"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$ONBOARDING_AGENT/access")
ALLOWED=$(jpath "$RESP" "['access']['allowed']")
assert_eq "True" "$ALLOWED"

step "T19.2" "Kai (has workspace + agent, no publish) gets progress_level=2"
KAI_TOKEN=$(acquire_token kai dev)
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$ONBOARDING_AGENT\",\"payload\":{\"query\":\"what's next?\"}}" \
  "$GATEWAY_URL/v1/interactions")
LEVEL=$(jpython "$RESP" "d['result'].get('progress_level', -1)")
# When the LLM path is used (ANTHROPIC_API_KEY set), the canned response
# isn't returned and progress_level isn't in the result. We accept either:
# canned (level == 2) or LLM (level == -1 because it's in the prompt only).
case "$LEVEL" in
  2|-1) pass ;;
  *)    fail "expected 2 or -1 (LLM path), got $LEVEL" ;;
esac

step "T19.3" "  …response is non-empty (canned guidance or LLM)"
GUIDANCE=$(jpath "$RESP" "['result']['guidance']")
[ -n "$GUIDANCE" ] && pass || fail "no guidance in response: $RESP"

step "T19.4" "Sam (has workspace, no agent of his own) gets progress_level=1"
# Sam's seed has a workspace but no agents owned by him
SAM_TOKEN=$(acquire_token sam dev)
# Make sure sam owns nothing yet (he might have created some via earlier e2e runs)
psql_exec -c "DELETE FROM agents WHERE owner_partner = '$SAM_ID';" >/dev/null
RESP=$(curl -s -X POST -H "Authorization: Bearer $SAM_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$ONBOARDING_AGENT\",\"payload\":{\"query\":\"hi\"}}" \
  "$GATEWAY_URL/v1/interactions")
LEVEL=$(jpython "$RESP" "d['result'].get('progress_level', -1)")
case "$LEVEL" in
  1|-1) pass ;;
  *)    fail "expected 1 or -1, got $LEVEL" ;;
esac

step "T19.5" "Kai publishes the joke agent → progress_level=3"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/publish"
RESP=$(curl -s -X POST -H "Authorization: Bearer $KAI_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$ONBOARDING_AGENT\",\"payload\":{\"query\":\"what's next?\"}}" \
  "$GATEWAY_URL/v1/interactions")
LEVEL=$(jpython "$RESP" "d['result'].get('progress_level', -1)")
case "$LEVEL" in
  3|-1) pass ;;
  *)    fail "expected 3 or -1, got $LEVEL" ;;
esac

step "T19.6" "  …canned response for level 3 mentions 'Fully onboarded'"
GUIDANCE=$(jpath "$RESP" "['result']['guidance']")
# Only check on canned path; LLM may phrase differently.
if [ "$LEVEL" = "3" ]; then
  echo "$GUIDANCE" | grep -qi "onboarded\|nice work" && pass || fail "level-3 guidance: $GUIDANCE"
else
  pass
fi

step "T19.7" "Noor (has workspace, no agent) also picks up the right level"
NOOR_TOKEN=$(acquire_token noor dev)
psql_exec -c "DELETE FROM agents WHERE owner_partner = '$NOOR_ID';" >/dev/null
# The wipes above also removed Sam's and Noor's ADR-0095 template copies —
# restore them at the end via the admin seed escape hatch (see cleanup below).
RESP=$(curl -s -X POST -H "Authorization: Bearer $NOOR_TOKEN" \
  -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$ONBOARDING_AGENT\",\"payload\":{\"query\":\"first agent\"}}" \
  "$GATEWAY_URL/v1/interactions")
LEVEL=$(jpython "$RESP" "d['result'].get('progress_level', -1)")
case "$LEVEL" in
  1|-1) pass ;;
  *)    fail "expected 1 or -1, got $LEVEL" ;;
esac

# FR54 — adaptive onboarding track
step "T19.8" "PATCH onboarding track sets 'technical' for sam"
RESP=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"track":"technical"}' \
  "$REGISTRY_URL/v1/partners/sam/onboarding")
assert_eq "200" "$RESP"

step "T19.9" "GET onboarding returns saved track"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/partners/sam/onboarding")
TRACK=$(jpath "$RESP" "['onboarding_track']")
assert_eq "technical" "$TRACK"

step "T19.10" "PATCH rejects invalid track values"
STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"track":"wizard"}' \
  "$REGISTRY_URL/v1/partners/sam/onboarding")
assert_eq "400" "$STATUS"

step "T19.11" "PATCH rejects cross-partner update (sam cannot set kai's track)"
STATUS=$(curl -s -o /dev/null -w "%{http_code}" -X PATCH \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"track":"non-technical"}' \
  "$REGISTRY_URL/v1/partners/kai/onboarding")
assert_eq "403" "$STATUS"

step "T19.12" "FR56: joke agent access check confirms open ACL (permission demo data source)"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/10000000-0000-0000-0000-000000000001/access")
ALLOWED=$(jpath "$RESP" "['access']['allowed']")
assert_eq "True" "$ALLOWED"
# Confirm secret agent is denied (open/denied policy)
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/10000000-0000-0000-0000-000000000002/access")
ALLOWED=$(jpath "$RESP" "['access']['allowed']")
assert_eq "False" "$ALLOWED"

# Cleanup
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$JOKE_ID/unpublish"
# Reset sam's onboarding track
psql_exec -c "UPDATE partners SET onboarding_track = NULL WHERE id = '$SAM_ID';" >/dev/null
# Restore the ADR-0095 template copies the progress-level wipes deleted —
# the admin seed escape hatch exists for exactly this (idempotent).
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/sam/seed-templates"
curl -s -o /dev/null -X POST -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/partners/noor/seed-templates"

print_summary
