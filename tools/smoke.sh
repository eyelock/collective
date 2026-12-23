#!/usr/bin/env bash
# Smoke test for the Phase 1 walking-skeleton loop with Keycloak JWT auth.
# Exercises: token acquisition → concierge → gateway → outbox → logger → interactions.
#
# Requires:
#   - Postgres on :5432
#   - Keycloak on :8080 (realm 'collective' imported)
#   - gateway on :7100, concierge on :7200

set -uo pipefail

KAI=00000000-0000-0000-0000-000000000001
SAM=00000000-0000-0000-0000-000000000003
JOKE=10000000-0000-0000-0000-000000000001
SECRET=10000000-0000-0000-0000-000000000002

KEYCLOAK_URL=${KEYCLOAK_URL:-http://localhost:8080}
REALM=${REALM:-collective}
CLIENT_ID=${CLIENT_ID:-collective-platform}

# token <username> <password> → echoes the access_token JWT
token() {
  curl -s -X POST "$KEYCLOAK_URL/realms/$REALM/protocol/openid-connect/token" \
    -H "Content-Type: application/x-www-form-urlencoded" \
    -d "grant_type=password&client_id=$CLIENT_ID&username=$1&password=$2" \
    | python3 -c "import json,sys; d=json.load(sys.stdin); print(d.get('access_token',''))"
}

echo "=================================================="
echo "  Acquiring tokens via password grant"
echo "=================================================="
KAI_TOKEN=$(token kai dev)
SAM_TOKEN=$(token sam dev)
if [ -z "$KAI_TOKEN" ] || [ -z "$SAM_TOKEN" ]; then
  echo "✗ Failed to acquire tokens. Is Keycloak up at $KEYCLOAK_URL ?"
  exit 1
fi
echo "✓ Got tokens (kai: ${#KAI_TOKEN} bytes, sam: ${#SAM_TOKEN} bytes)"

call() {
  local name="$1" jwt="$2" agent="$3"
  echo ""
  echo "--- $name ---"
  if [ -z "$jwt" ]; then
    curl -s -o /tmp/collective-smoke-body -w "HTTP %{http_code}\n" -X POST http://localhost:7200/v1/concierge/broker \
      -H "Content-Type: application/json" \
      -d "{\"agent_id\":\"$agent\"}"
  else
    curl -s -o /tmp/collective-smoke-body -w "HTTP %{http_code}\n" -X POST http://localhost:7200/v1/concierge/broker \
      -H "Content-Type: application/json" \
      -H "Authorization: Bearer $jwt" \
      -d "{\"agent_id\":\"$agent\"}"
  fi
  python3 -m json.tool < /tmp/collective-smoke-body 2>/dev/null || cat /tmp/collective-smoke-body
}

echo ""
echo "=================================================="
echo "  Health"
echo "=================================================="
echo "Gateway:   $(curl -s http://localhost:7100/health)"
echo "Concierge: $(curl -s http://localhost:7200/health)"

echo ""
echo "=================================================="
echo "  Discovery (Kai, authenticated)"
echo "=================================================="
curl -s -H "Authorization: Bearer $KAI_TOKEN" 'http://localhost:7200/v1/concierge/discover' \
  | python3 -m json.tool

echo ""
echo "=================================================="
echo "  Discovery with bad token (expect 401)"
echo "=================================================="
curl -s -o /tmp/collective-smoke-body -w "HTTP %{http_code}\n" \
  -H "Authorization: Bearer invalid.jwt.here" 'http://localhost:7200/v1/concierge/discover'
python3 -m json.tool < /tmp/collective-smoke-body 2>/dev/null || cat /tmp/collective-smoke-body

echo ""
echo "=================================================="
echo "  Broker calls (auth via JWT, concierge forwards to gateway)"
echo "=================================================="
call "Kai → joke   (open access — expect 200)"    "$KAI_TOKEN" "$JOKE"
call "Sam → joke   (open access — expect 200)"    "$SAM_TOKEN" "$JOKE"
call "Kai → secret (owner — expect 200)"          "$KAI_TOKEN" "$SECRET"
call "Sam → secret (DENIED — expect 403)"         "$SAM_TOKEN" "$SECRET"
call "anon → joke  (no Authorization — expect 401)" "" "$JOKE"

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

rm -f /tmp/collective-smoke-body
