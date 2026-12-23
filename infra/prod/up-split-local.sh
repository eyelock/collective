#!/usr/bin/env bash
# up-split-local.sh — bring up the full ADR-0163 S2+S4 three-project split
# LOCALLY, in one command: infra layer (postgres + keycloak + Caddy) + prod
# channel + edge channel, against shared infra, each channel on its own
# database — then prove Caddy's host-routing fact (S4): c0's host reaches the
# edge channel, every other host reaches prod, and /auth/* reaches the one
# shared Keycloak.
#
#   ./up-split-local.sh
#
# This is the local acceptance vehicle (rehearsal vehicle 2 — no box, no deploy
# scripts). It layers the *.acceptance.yml overlays (published ports, dev-realm
# import) over the box-shaped base compose files, in the correct order, waiting
# for each layer's health gate before starting the next.
#
# Prereqcs:
#   - Images built: `make images` (collective-<svc>:dev).
#   - Signing key: COLLECTIVE_SIGNING_KEY_PEM exported, OR
#     infra/dev/collective-signing.pem present (`make dev-keys`) — this script
#     loads it from there when the env var is unset.
#
# Tear down with ./down-split-local.sh (adds `-v` to drop the databases).
set -euo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"
cd "$HERE"

INFRA=(-f compose.infra.yml   -f compose.infra.acceptance.yml   -p collective-infra --env-file env.infra)
PROD=(-f compose.channel.yml  -f compose.channel.acceptance.yml -p collective-prod  --env-file env.prod-channel)
EDGE=(-f compose.channel.yml  -f compose.channel.acceptance.yml -p collective-edge  --env-file env.edge-channel)

log() { printf '\n=== %s ===\n' "$*"; }

# The gateway + notifier need the RSA signing PEM (multi-line — can't live in an
# env-file). Prefer an already-exported value; else load the dev key.
if [ -z "${COLLECTIVE_SIGNING_KEY_PEM:-}" ]; then
  PEM="$HERE/../dev/collective-signing.pem"
  [ -f "$PEM" ] || { echo "COLLECTIVE_SIGNING_KEY_PEM unset and $PEM missing — run 'make dev-keys' or export the key" >&2; exit 1; }
  COLLECTIVE_SIGNING_KEY_PEM="$(cat "$PEM")"
fi
export COLLECTIVE_SIGNING_KEY_PEM

# wait_healthy CONTAINER — block until docker reports it healthy.
wait_healthy() {
  local c="$1" s
  until s="$(docker inspect --format '{{.State.Health.Status}}' "$c" 2>/dev/null)"; [ "$s" = "healthy" ]; do
    [ "$s" = "unhealthy" ] && { echo "$c went unhealthy" >&2; docker logs --tail 30 "$c" >&2; exit 1; }
    sleep 3
  done
  echo "  $c healthy"
}

log "shared network"
./ensure-shared-network.sh

log "infra layer (postgres 3 DBs + keycloak on its own DB)"
docker compose "${INFRA[@]}" up -d
wait_healthy collective-infra-postgres-1
wait_healthy collective-infra-keycloak-1

log "prod channel (-> collective_prod)"
docker compose "${PROD[@]}" up -d
wait_healthy collective-prod-gateway-1

log "edge channel (-> collective_edge)"
docker compose "${EDGE[@]}" up -d
wait_healthy collective-edge-gateway-1

log "up — infra + both channels healthy"
docker compose "${PROD[@]}" ps
docker compose "${EDGE[@]}" ps

# --- ADR-0163 S4 host-routing proof --------------------------------------
# Caddy is already up (part of the INFRA layer above, "up -d" started it once
# Keycloak was healthy). Prove it by HOST, not by port: c0's host reaches the
# edge channel, every other host (including one that was never explicitly
# added anywhere) reaches prod, and /auth/realms/* reaches the one shared Keycloak.
#
# C0_HOST is the local-acceptance alias (caddy/Caddyfile's @c0 matcher), NOT
# the real production hostname: Caddy's automatic HTTPS installs an implicit
# 308-to-HTTPS redirect on port 80 for c0.collectives.eyelock.net (and
# c1.collectives.eyelock.net) because it manages certificates for them — that
# redirect wins over anything this script asks of the :80 catch-all block, and
# there is no real ACME cert to redirect to locally. C1_HOST and
# NEW_TENANT_HOST are plain unlisted hostnames — Caddy manages TLS for
# nothing but the two names above, so any other host reaches the :80
# catch-all's default branch (prod) exactly like production's wildcard case.
C0_HOST="c0.acceptance.local"
C1_HOST="c1.acceptance.local"
NEW_TENANT_HOST="never-provisioned.collectives.eyelock.net"

wait_http() {  # wait_http HOST PATH WANT-CODE
  local host="$1" path="$2" want="$3" tries=0 code=""
  until [ "$code" = "$want" ]; do
    code="$(curl -s -o /dev/null -w '%{http_code}' -H "Host: $host" "http://localhost${path}" || true)"
    [ "$code" = "$want" ] && break
    tries=$((tries + 1))
    [ "$tries" -ge 30 ] && { echo "timed out waiting for Host: $host $path to return $want (last: ${code:-<none>})" >&2; exit 1; }
    sleep 2
  done
  echo "  Host: $host  $path -> $code"
}

log "host-routing: c0 -> edge, c1 -> prod, an unlisted host -> prod (no Caddy-core edit)"
wait_http "$C0_HOST" /health 200
wait_http "$C1_HOST" /health 200
wait_http "$NEW_TENANT_HOST" /health 200

log "host-routing: /auth/realms/* reaches the ONE shared Keycloak from either host (ADR-0163 §6)"
for h in "$C0_HOST" "$C1_HOST"; do
  # The c0 realm: the master realm is not public (see caddy/c0-routes.conf).
  body="$(curl -s -H "Host: $h" http://localhost/auth/realms/c0/.well-known/openid-configuration)"
  echo "$body" | grep -q '"issuer"' || { echo "Host: $h /auth/realms/c0 did not reach Keycloak: $body" >&2; exit 1; }
  echo "  Host: $h  /auth/realms/c0/.well-known/openid-configuration -> issuer present (shared Keycloak)"
done

log "host-routing: causal proof c0 depends on edge, c1 does not (stop the edge gateway)"
docker stop collective-edge-gateway-1 >/dev/null
edge_down_code="$(curl -s -o /dev/null -w '%{http_code}' -H "Host: $C0_HOST" http://localhost/health || true)"
prod_unaffected_code="$(curl -s -o /dev/null -w '%{http_code}' -H "Host: $C1_HOST" http://localhost/health || true)"
docker start collective-edge-gateway-1 >/dev/null
wait_healthy collective-edge-gateway-1
[ "$edge_down_code" != "200" ] || { echo "Host: $C0_HOST still returned 200 with the edge gateway stopped — it is NOT routing to edge" >&2; exit 1; }
[ "$prod_unaffected_code" = "200" ] || { echo "Host: $C1_HOST broke when the EDGE gateway stopped (got $prod_unaffected_code) — channels are cross-wired" >&2; exit 1; }
echo "  edge gateway stopped: Host $C0_HOST -> $edge_down_code (broke, as expected)   Host $C1_HOST -> $prod_unaffected_code (unaffected)"
wait_http "$C0_HOST" /health 200
log "host-routing proof PASSED"
