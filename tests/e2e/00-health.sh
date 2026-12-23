#!/usr/bin/env bash
# 00 — Health checks. Prerequisite for every other E2E test.
#     If this fails, the platform isn't running. Boot it before continuing.

set -uo pipefail
HERE=$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)
# shellcheck disable=SC1091
. "$HERE/lib.sh"

echo "===  Tutorial 0 — Health  ============================================"

step "T0.1" "Postgres container is healthy"
state=$(docker compose ps --format '{{.Service}} {{.Health}}' 2>/dev/null | awk '$1=="postgres"{print $2}')
[ "$state" = "healthy" ] && pass || fail "postgres state: '${state:-not-running}'"

step "T0.2" "Keycloak realm 'c0' is reachable"
status=$(http_status "$KEYCLOAK_URL/realms/$REALM/.well-known/openid-configuration")
assert_eq "200" "$status"

step "T0.3" "Registry /health returns ok"
body=$(curl -s --max-time 2 "$REGISTRY_URL/health")
assert_eq "ok" "$(jpath "$body" "['status']" 2>/dev/null || echo missing)"

step "T0.4" "Gateway /health returns ok"
body=$(curl -s --max-time 2 "$GATEWAY_URL/health")
assert_eq "ok" "$(jpath "$body" "['status']" 2>/dev/null || echo missing)"

step "T0.5" "Concierge /health returns ok"
body=$(curl -s --max-time 2 "$CONCIERGE_URL/health")
assert_eq "ok" "$(jpath "$body" "['status']" 2>/dev/null || echo missing)"

step "T0.6" "Meter /health returns ok"
body=$(curl -s --max-time 2 "$METER_URL/health")
assert_eq "ok" "$(jpath "$body" "['status']" 2>/dev/null || echo missing)"

print_summary
