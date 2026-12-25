#!/usr/bin/env bash
# Smoke test for the Phase 1 walking-skeleton loop with Keycloak JWT auth.
# Exercises: token acquisition → concierge → gateway → outbox → logger → interactions.
#
# Requires:
#   - Postgres on :5432
#   - Keycloak on :8080 (dev realm 'c0' imported)
#   - gateway on :7100, registry on :7101, concierge on :7200
#
# Exits non-zero when a call answers with a status other than the expected one.

set -uo pipefail

# The token, agent lookup and assertion helpers, and the KEYCLOAK_URL, REALM,
# CLIENT_ID and service URL defaults, are the e2e suite's.
# shellcheck source=tests/e2e/lib.sh
. "$(dirname "${BASH_SOURCE[0]}")/../tests/e2e/lib.sh"

# The collective-owned tell-me-a-joke template: open to everyone.
JOKE=10000000-0000-0000-0000-000000000001

BODY=$(mktemp)
trap 'rm -f "$BODY"' EXIT

echo "=================================================="
echo "  Acquiring tokens via password grant"
echo "=================================================="
KAI_TOKEN=$(acquire_token kai dev)
SAM_TOKEN=$(acquire_token sam dev)
if [ -z "$KAI_TOKEN" ] || [ -z "$SAM_TOKEN" ]; then
  echo "✗ Failed to acquire tokens. Is Keycloak up at $KEYCLOAK_URL ?"
  exit 1
fi
echo "✓ Got tokens (kai: ${#KAI_TOKEN} bytes, sam: ${#SAM_TOKEN} bytes)"

# Each partner holds their own copy of tell-me-a-secret under a fresh id, so
# look up Kai's.
SECRET=$(agent_id_by_name "$KAI_TOKEN" kai tell-me-a-secret)
if [ -z "$SECRET" ]; then
  echo "✗ Kai has no tell-me-a-secret agent. Is the registry up at $REGISTRY_URL ?"
  exit 1
fi

show_body() {
  python3 -m json.tool < "$BODY" 2>/dev/null || cat "$BODY"
}

# call <name> <expected status> <jwt, or empty for anonymous> <agent id>
call() {
  local name="$1" expected="$2" jwt="$3" agent="$4"
  local auth=()
  [ -n "$jwt" ] && auth=(-H "Authorization: Bearer $jwt")
  echo ""
  echo "--- $name ---"
  : > "$BODY"
  step "HTTP $expected" "$name"
  assert_eq "$expected" "$(http_status -o "$BODY" -X POST "$CONCIERGE_URL/v1/concierge/broker" \
    -H "Content-Type: application/json" \
    ${auth[@]+"${auth[@]}"} \
    -d "{\"agent_id\":\"$agent\"}")"
  show_body
}

echo ""
echo "=================================================="
echo "  Health"
echo "=================================================="
echo "Gateway:   $(curl -s "$GATEWAY_URL/health")"
echo "Concierge: $(curl -s "$CONCIERGE_URL/health")"

echo ""
echo "=================================================="
echo "  Discovery (Kai, authenticated)"
echo "=================================================="
curl -s -H "Authorization: Bearer $KAI_TOKEN" "$CONCIERGE_URL/v1/concierge/discover" \
  | python3 -m json.tool

echo ""
echo "=================================================="
echo "  Discovery with bad token (expect 401)"
echo "=================================================="
step "HTTP 401" "discover with a bad token"
assert_eq "401" "$(http_status -o "$BODY" -H "Authorization: Bearer invalid.jwt.here" \
  "$CONCIERGE_URL/v1/concierge/discover")"
show_body

echo ""
echo "=================================================="
echo "  Broker calls (auth via JWT, concierge forwards to gateway)"
echo "=================================================="
call "Kai → joke   (open access)"      200 "$KAI_TOKEN" "$JOKE"
call "Sam → joke   (open access)"      200 "$SAM_TOKEN" "$JOKE"
call "Kai → secret (owner)"            200 "$KAI_TOKEN" "$SECRET"
call "Sam → secret (DENIED)"           403 "$SAM_TOKEN" "$SECRET"
call "anon → joke  (no Authorization)" 401 ""           "$JOKE"

echo ""
echo "Waiting for logger to drain outbox..."
sleep 1

echo ""
echo "=================================================="
echo "  Outbox events (this run only)"
echo "=================================================="
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT event_type, payload->>'agent_name' AS agent, payload->>'status' AS status,
         CASE WHEN processed_at IS NULL THEN 'pending' ELSE 'processed' END AS state,
         to_char(created_at, 'HH24:MI:SS.MS') AS at
  FROM outbox_events
  WHERE created_at > now() - interval '30 seconds'
  ORDER BY created_at;
"

echo ""
echo "=================================================="
echo "  Interactions (this run only)"
echo "=================================================="
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT
    (SELECT username FROM partners WHERE id = caller_partner) AS caller,
    agent_name,
    engagement_level AS level,
    status,
    to_char(occurred_at, 'HH24:MI:SS') AS at
  FROM interactions
  WHERE occurred_at > now() - interval '30 seconds'
  ORDER BY occurred_at;
"

echo ""
echo "Waiting for meter to project..."
sleep 1

echo ""
echo "=================================================="
echo "  Usage aggregates (running totals across all runs)"
echo "=================================================="
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT
    (SELECT username FROM partners WHERE id = caller_partner) AS caller,
    (SELECT name     FROM agents   WHERE id = agent_id)       AS agent,
    period_day, status, interaction_count
  FROM usage_aggregates
  ORDER BY period_day DESC, caller, agent, status;
"

echo ""
if [ "$FAIL" -gt 0 ]; then
  echo "✗ smoke failed: $FAIL call(s) answered with an unexpected status, $PASS as expected"
  exit 1
fi
echo "✓ smoke passed: all $PASS calls answered as expected"
