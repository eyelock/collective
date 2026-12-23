#!/usr/bin/env bash
# suspend-c0.sh — kill switch for the c0 collective.
#
# Operates at two enforcement points without touching any containers:
#
#   Caddy     — overwrites c0-routes.conf with a bare `respond 503` block
#               and triggers a live `caddy reload` (zero-downtime config swap).
#   Keycloak  — disables/enables the c0 realm via kcadm.sh so KC refuses
#               all token requests for the realm immediately.
#
# ADR-0163 S4: both Caddy and Keycloak now live in the shared INFRA layer
# (compose.infra.yml), not the old single collective-prod project — c0's
# realm is unchanged/unmoved (ADR-0163 §6, shared Keycloak), only the app data
# and routing are channel-scoped. Resumed routing targets the EDGE channel's
# gateway/web/registry (edge-gateway:7100 / edge-web:7500 / edge-registry:7101,
# channel-qualified aliases on collective-shared — the bare names do not resolve
# on that network, compose.channel.yml) because c0 is rehomed to edge.
#
# Idempotent: safe to call multiple times in the same state.
#
# Usage:
#   suspend-c0.sh suspend   close c0 (Caddy → 503, KC realm → disabled)
#   suspend-c0.sh resume    reopen c0 (Caddy → normal routing, KC realm → enabled)
#
# Called by autoupdate.sh when it detects a C0_SUSPENDED SSM-parameter change.
# Can also be invoked manually on the box for immediate effect.
#
# Operator shortcuts (no SSH needed — autoupdate.sh picks these up within 5 min):
#   aws ssm put-parameter --name /collective/prod/C0_SUSPENDED --value true  --overwrite
#   aws ssm put-parameter --name /collective/prod/C0_SUSPENDED --value false --overwrite
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"

PROD_DIR="${COLLECTIVE_PROD_DIR:-/opt/collective}"
# ADR-0163 S4: Caddy + Keycloak both moved into compose.infra.yml (the shared
# infra layer) — this is the compose file that has both `keycloak` and `caddy`
# services now, not the old single-project compose.yml.
COMPOSE_FILE="${COLLECTIVE_COMPOSE_FILE:-$PROD_DIR/compose.infra.yml}"
# ┌─ PHASE-C SEAM (NOT this slice — S3/deploy owns the box env-file topology).
# │  render-config.sh already anticipates a per-layer env-file split
# │  (infra env-file for POSTGRES_PASSWORD/KEYCLOAK_ADMIN_PASSWORD, one
# │  env-file per channel) but does not wire box paths for it yet. Until S3
# │  lands that, this stays the one legacy box env-file; COLLECTIVE_ENV_FILE
# │  lets an operator point it at the infra env-file once that split ships.
# └─
ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
CADDY_DIR="$PROD_DIR/caddy"
SENTINEL="/etc/collective/c0-suspended"

LOG_FILE="/var/log/collective/autoupdate.log"
log() { printf '%s  suspend-c0: %s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$*" | tee -a "$LOG_FILE"; }
die() { log "ERROR: $*"; exit 1; }

# --- argument ----------------------------------------------------------------
ACTION="${1:-}"
case "$ACTION" in
  suspend|resume) ;;
  *) printf 'Usage: suspend-c0.sh suspend|resume\n' >&2; exit 2 ;;
esac

# --- read credentials --------------------------------------------------------
KC_ADMIN=$(grep -m1 '^KEYCLOAK_ADMIN=' "$ENV_FILE" | cut -d= -f2-)
KC_ADMIN_PASSWORD=$(grep -m1 '^KEYCLOAK_ADMIN_PASSWORD=' "$ENV_FILE" | cut -d= -f2-)
[ -z "$KC_ADMIN" ] && die "KEYCLOAK_ADMIN not set in $ENV_FILE"
[ -z "$KC_ADMIN_PASSWORD" ] && die "KEYCLOAK_ADMIN_PASSWORD not set in $ENV_FILE"

# --- compose helper ----------------------------------------------------------
dc_exec() {
  # exec a command in a running service container; -T = no TTY (scripted use)
  docker compose -f "$COMPOSE_FILE" --env-file "$ENV_FILE" exec -T "$@"
}

# --- Caddy route file --------------------------------------------------------
ROUTES_FILE="$CADDY_DIR/c0-routes.conf"
[ -f "$ROUTES_FILE" ] || die "c0-routes.conf not found at $ROUTES_FILE — has this release been deployed?"

write_suspended_routes() {
  cat > "$ROUTES_FILE" <<'CADDYCONF'
# c0 suspended — all requests return 503.
# Restored to active routing by: suspend-c0.sh resume
handle {
	respond "Service temporarily unavailable" 503
}
CADDYCONF
}

write_active_routes() {
  # edge-gateway / edge-web / edge-registry (NOT the bare names) — c0 is rehomed
  # to the edge channel (ADR-0163 S4); Caddy lives on collective-shared, where
  # only the channel-qualified aliases resolve. keycloak stays bare — shared infra.
  cat > "$ROUTES_FILE" <<'CADDYCONF'
@keycloak {
	vars_regexp {http.request.uri} ^/auth/(realms|resources)(/(\.well-known|[A-Za-z0-9_@~-][A-Za-z0-9._@~-]*))+/?(\?.*)?$
	not path /auth/realms/master /auth/realms/master/*
}
handle @keycloak {
	reverse_proxy keycloak:8080 {
		header_up X-Forwarded-Proto {scheme}
		header_up X-Forwarded-Host {host}
		header_up X-Real-IP {remote_host}
	}
}
@auth_closed path /auth /auth/*
handle @auth_closed {
	respond 404
}

# Service-to-service endpoints are not public (ADR-0031 invariant 4). The one
# exception is release-announce, which the release workflow calls from outside.
@internal {
	path /v1/internal /v1/internal/*
	not path /v1/internal/release-announce
}
handle @internal {
	respond 404
}

handle /v1/* {
	reverse_proxy edge-gateway:7100
}

handle /health {
	reverse_proxy edge-gateway:7100
}

handle /schedule/feed/* {
	reverse_proxy edge-gateway:7100
}

@git vars_regexp {http.request.uri} ^/git(/(\.well-known|[A-Za-z0-9_-][A-Za-z0-9._-]*))+(\?.*)?$
handle @git {
	reverse_proxy edge-registry:7101
}

handle {
	reverse_proxy edge-web:7500
}
CADDYCONF
}

reload_caddy() {
  log "reloading Caddy"
  dc_exec caddy caddy reload --config /etc/caddy/Caddyfile 2>&1 | while IFS= read -r line; do log "caddy: $line"; done || die "caddy reload failed — check 'docker compose logs caddy'"
}

# --- Keycloak realm toggle ---------------------------------------------------
kc_set_realm_enabled() {
  local enabled="$1"   # true or false
  log "setting c0 realm enabled=$enabled in Keycloak"
  dc_exec keycloak \
    /opt/keycloak/bin/kcadm.sh update realms/c0 \
      -s "enabled=${enabled}" \
      --server "http://localhost:8080/auth" \
      --realm master \
      --user "$KC_ADMIN" \
      --password "$KC_ADMIN_PASSWORD" \
      --no-config 2>&1 | while IFS= read -r line; do log "kcadm: $line"; done \
    || die "kcadm realm update failed — check Keycloak is running and credentials are correct"
}

# --- main --------------------------------------------------------------------
if [ "$ACTION" = "suspend" ]; then
  log "suspending c0"
  write_suspended_routes
  reload_caddy
  kc_set_realm_enabled false
  touch "$SENTINEL"
  log "c0 suspended — Caddy returns 503, KC realm disabled"
else
  log "resuming c0"
  write_active_routes
  reload_caddy
  kc_set_realm_enabled true
  rm -f "$SENTINEL"
  log "c0 resumed — normal routing restored, KC realm enabled"
fi
