#!/usr/bin/env bash
# 25 — Partner-hosted runtime dispatch (Phase 3 #0/#1; ADR-0026/0032/0035).
#
# Proves the call-token round-trip end to end:
#   - an agent registered with a runtime_url dispatches to the Partner runtime
#     (the mock-runtime stand-in), not the local path
#   - the gateway MINTS a short-lived call-token; the mock VERIFIES it against
#     the gateway's published JWKS and only then responds (NFR9 mutual trust)
#   - the runtime's response (incl. mandatory safeguards, FR35/36/37) round-trips
#   - usage (model/tokens) is recorded the same way the local path records it
#   - runtime_url is validated on create; empty runtime_url keeps the local path
#
# Requires the mock-runtime on :7600 (started by `make dev` / CI). Cleans up its
# test agents on entry so repeated runs are deterministic.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "=== Tutorial 27 — Partner-hosted Runtime Dispatch ================="

: "${MOCK_RUNTIME_URL:=http://localhost:7600}"
# Probe URL: where THIS script reaches the mock from the host. Defaults to the
# registered URL; differs under containerized acceptance (gateway dials
# mock-runtime:7600 in-network, the host probes the published localhost:7600).
: "${MOCK_RUNTIME_PROBE_URL:=$MOCK_RUNTIME_URL}"

KAI_ID="00000000-0000-0000-0000-000000000001"   # the caller
SAM_TOKEN=$(acquire_token sam)                   # agent owner
KAI_TOKEN=$(acquire_token kai)                   # caller
SAM_WS_SLUG="sam"
RUNTIME_AGENT="runtime-echo-e2e"
LOCAL_AGENT="runtime-absent-e2e"

# Idempotency.
psql_exec -c "DELETE FROM agents WHERE name IN ('$RUNTIME_AGENT','$LOCAL_AGENT');" >/dev/null

step "T27.0" "mock-runtime is reachable on :7600"
if [ "$(http_status "$MOCK_RUNTIME_PROBE_URL/health")" = "200" ]; then
  pass
else
  fail "mock-runtime not running at $MOCK_RUNTIME_PROBE_URL — start it via 'make dev' (mprocs proc 'mock-runtime')"
  print_summary
fi

step "T27.1" "Sam registers an agent with a runtime_url"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"$RUNTIME_AGENT\",\"description\":\"Partner-hosted echo agent\",\"response_field\":\"answer\",\"runtime_url\":\"$MOCK_RUNTIME_URL\"}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agents")
AGENT_ID=$(jpath "$RESP" "['agent_id']")
[ -n "$AGENT_ID" ] && [ "$AGENT_ID" != "None" ] && pass || fail "no agent_id: $RESP"

step "T27.2" "  …runtime_url persisted on the agent record"
RESP=$(curl -s -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID")
assert_eq "$MOCK_RUNTIME_URL" "$(jpath "$RESP" "['runtime_url']")"

step "T27.2b" "  …another member sees that it is hosted, not where"
RESP=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID")
assert_eq "True False" "$(jpython "$RESP" "str(d['hosted'])+' '+str('runtime_url' in d)")"

step "T27.3" "Sam opens the agent to everyone (open/full ACL)"
STATUS=$(http_status -X PUT -H 'Content-Type: application/json' \
  -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$AGENT_ID/acls")
assert_eq "200" "$STATUS"

step "T27.4" "Kai interacts — the gateway dispatches to the Partner runtime"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$AGENT_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"hello runtime\"}}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/interactions")
assert_eq "ok" "$(jpath "$RESP" "['status']")"

step "T27.5" "  …the response came from the mock runtime (it verified the call-token)"
ANSWER=$(jpath "$RESP" "['result']['answer']")
# The mock only responds after VerifyCallToken succeeds, and echoes the verified
# caller partner — so this text proves mint→verify round-tripped.
case "$ANSWER" in
  *"verified the call-token"*"$KAI_ID"*) pass ;;
  *) fail "unexpected answer (verification text missing): $ANSWER" ;;
esac

step "T27.6" "  …usage recorded from the runtime response (model surfaced)"
assert_eq "mock-runtime/echo-1" "$(jpath "$RESP" "['result']['model']")"

step "T27.7" "  …the gateway's authoritative safeguards envelope is attached"
assert_nonempty "$(jpath "$RESP" "['safeguards']['ai_declaration']")"

step "T27.8" "  …an interaction.executed row lands for the runtime call"
sleep 2
INT_COUNT=$(psql_count "interactions WHERE agent_id='$AGENT_ID' AND status='ok'")
[ "$INT_COUNT" -ge "1" ] && pass || fail "interactions for runtime agent = $INT_COUNT"

step "T27.9" "  …meter rolls the interaction into usage_aggregates"
sleep 1
USAGE=$(psql_count "usage_aggregates WHERE caller_partner='$KAI_ID' AND agent_id='$AGENT_ID' AND status='ok'")
[ "$USAGE" -ge "1" ] && pass || fail "usage_aggregates rows = $USAGE"

step "T27.10" "runtime_url is validated on create — a non-URL is rejected"
STATUS=$(http_status -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"bad-runtime-url-e2e\",\"runtime_url\":\"not-a-url\"}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agents")
assert_eq "400" "$STATUS"

step "T27.11" "An agent without a runtime_url still uses the local path"
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"name\":\"$LOCAL_AGENT\",\"description\":\"local path\",\"response_field\":\"answer\"}" \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/workspaces/$SAM_WS_SLUG/agents")
LOCAL_ID=$(jpath "$RESP" "['agent_id']")
curl -s -X PUT -H 'Content-Type: application/json' -d '{"acls":[{"subject":"open","level":"full"}]}' \
  -H "Authorization: Bearer $SAM_TOKEN" "$REGISTRY_URL/v1/agents/$LOCAL_ID/acls" >/dev/null
RESP=$(curl -s -X POST -H 'Content-Type: application/json' \
  -d "{\"agent_id\":\"$LOCAL_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"query\":\"hi\"}}" \
  -H "Authorization: Bearer $KAI_TOKEN" "$GATEWAY_URL/v1/interactions")
# Local path for an unknown canned agent returns an error result (no mock text) —
# the point is it did NOT dispatch to the runtime. Status field still returns.
ANSWER=$(jpath "$RESP" "['result']['answer']" 2>/dev/null || echo "")
case "$ANSWER" in
  *"verified the call-token"*) fail "local-path agent unexpectedly hit the runtime" ;;
  *) pass ;;
esac

print_summary
