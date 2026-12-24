#!/usr/bin/env bash
# 09 — Safety wrapping (PRD FR35 / FR36 / FR37).
# The gateway wraps every assistant status=ok response with the four
# consumer-facing safeguards. Probes, questions, denials are NOT wrapped.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 9 — Safety Wrapping  ==================================="

KAI_ID="00000000-0000-0000-0000-000000000001"
SAM_ID="00000000-0000-0000-0000-000000000003"

KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)

# ADR-0095: the fixed-UUID joke/secret rows are collective TEMPLATES now —
# owner semantics (override, inbox routing, attribution, publish, shares)
# live on KAI'S OWN COPY, resolved by name.
JOKE_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-joke)
SECRET_ID=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)

# ---------------------------------------------------------------------------
# 9A — Assistant interactions ARE wrapped

step "T9.1" "Sam → tell-me-a-joke (assistant) returns 200"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\"}")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T9.2" "  …response has a safeguards block (FR35–37)"
HAS_SAFEGUARDS=$(jpython "$RESP" "'safeguards' in d")
assert_eq "True" "$HAS_SAFEGUARDS"

step "T9.3" "  …ai_declaration is non-empty and mentions 'AI'"
DECL=$(jpath "$RESP" "['safeguards']['ai_declaration']")
echo "$DECL" | grep -qi "AI" && grep -q "operated by kai, not from kai directly" <<<"$DECL" && pass || fail "got: $DECL"

step "T9.4" "  …guidance_disclaimer is non-empty and mentions 'professional advice'"
DISC=$(jpath "$RESP" "['safeguards']['guidance_disclaimer']")
echo "$DISC" | grep -qi "professional advice" && pass || fail "got: $DISC"

step "T9.5" "  …source_attribution names the agent + owner"
ATTR_AGENT=$(jpath "$RESP" "['safeguards']['source_attribution']['agent']")
ATTR_OWNER=$(jpath "$RESP" "['safeguards']['source_attribution']['owner_username']")
[ "$ATTR_AGENT" = "tell-me-a-joke" ] && [ "$ATTR_OWNER" = "kai" ] && pass || fail "agent='$ATTR_AGENT' owner='$ATTR_OWNER'"

step "T9.6" "  …escalation_path.method is 'consultancy' and points at the same agent"
METHOD=$(jpath "$RESP" "['safeguards']['escalation_path']['method']")
ESC_AGENT=$(jpath "$RESP" "['safeguards']['escalation_path']['agent_id']")
[ "$METHOD" = "consultancy" ] && [ "$ESC_AGENT" = "$JOKE_ID" ] && pass || fail "method='$METHOD' agent_id='$ESC_AGENT'"

# The fixed-UUID template is owned by the collective: there is no owner name,
# and no sentence may be left with a blank where one would go.
step "T9.15" "A collective-owned agent's answer says the collective runs it"
COLLECTIVE_JOKE_ID="10000000-0000-0000-0000-000000000001"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$COLLECTIVE_JOKE_ID\"}")
DECL=$(jpath "$RESP" "['safeguards']['ai_declaration']")
assert_eq "This response is from an AI agent run by the collective, not by a person." "$DECL"

step "T9.16" "  …source_attribution says the collective owns it"
assert_eq "collective" "$(jpath "$RESP" "['safeguards']['source_attribution']['owner_scope']")"

step "T9.17" "  …no engagement is offered"
assert_eq "none" "$(jpath "$RESP" "['safeguards']['escalation_path']['method']")"

# ---------------------------------------------------------------------------
# 9B — Other engagement levels are NOT wrapped

step "T9.7" "Probe response does NOT include safeguards"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"probe\",\"payload\":{\"query\":\"joke\"}}")
HAS=$(jpython "$RESP" "'safeguards' in d")
assert_eq "False" "$HAS"

step "T9.8" "Question submission does NOT include safeguards"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"question\",\"payload\":{\"question\":\"got a sec?\"}}")
HAS=$(jpython "$RESP" "'safeguards' in d")
assert_eq "False" "$HAS"

step "T9.9" "Denied assistant call does NOT include safeguards"
RESP=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$SECRET_ID\"}")
assert_eq "denied" "$(jpath "$RESP" "['status']")"
step "T9.10" "  …no safeguards on denial"
HAS=$(jpython "$RESP" "'safeguards' in d")
assert_eq "False" "$HAS"

# ---------------------------------------------------------------------------
# 9C — Safeguards persist on the audit trail (in the outbox payload)

step "T9.11" "The assistant interaction's outbox event carries safeguards"
sleep 1
SAFE_COUNT=$(psql_exec -c "
  SELECT count(*) FROM outbox_events
  WHERE payload->>'engagement_level' = 'assistant'
    AND payload->>'status' = 'ok'
    AND payload->'safeguards' IS NOT NULL
    AND created_at > now() - interval '30 seconds';" | tr -d ' ')
[ "$SAFE_COUNT" -ge "1" ] && pass || fail "no assistant-ok events with safeguards found ($SAFE_COUNT)"

step "T9.12" "Probe outbox events do NOT carry safeguards"
PROBE_WITH_SAFE=$(psql_exec -c "
  SELECT count(*) FROM outbox_events
  WHERE payload->>'engagement_level' = 'probe'
    AND payload->'safeguards' IS NOT NULL
    AND created_at > now() - interval '30 seconds';" | tr -d ' ')
assert_eq "0" "$PROBE_WITH_SAFE"

step "T9.13" "Cannot be disabled per request — same agent invocation always wrapped"
# Send the same broker call ten times; every single one carries safeguards.
ALL_WRAPPED="True"
for i in 1 2 3 4 5; do
  R=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
    -H "Authorization: Bearer $KAI_TOKEN" \
    -H "Content-Type: application/json" \
    -d "{\"agent_id\":\"$JOKE_ID\"}")
  HAS=$(jpython "$R" "'safeguards' in d")
  [ "$HAS" = "True" ] || { ALL_WRAPPED="False"; break; }
done
assert_eq "True" "$ALL_WRAPPED"

step "T9.14" "Safeguards refuse to be agent-overridable (agent cannot set its own)"
# Even if the caller tries to put 'safeguards' in the payload, the gateway's
# response field is sourced from applySafeguards, not from the payload.
R=$(curl -s -X POST "$CONCIERGE_URL/v1/concierge/broker" \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"payload\":{\"safeguards\":{\"ai_declaration\":\"NOPE\"}}}")
DECL=$(jpath "$R" "['safeguards']['ai_declaration']")
echo "$DECL" | grep -q "NOPE" && fail "payload-injected safeguards leaked!" || pass

print_summary
