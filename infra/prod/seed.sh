#!/usr/bin/env bash
# seed.sh — run a collective's demo seed ON THE BOX, once (ADR-0112 P4).
#
# Called by provision.sh for each `seed:true` collective. The demo-seed image
# carries the canonical "c0 at day 60" scenario; this script supplies the real
# persona passwords (from the env-file) + the box URLs. The trick that makes it
# work on-box (vs the workstation path in seed-c0.sh):
#   - keycloak + gateway are reached at the PUBLIC host, but the host is pinned to
#     caddy's container IP (--add-host). Caddy forwards X-Forwarded-Host, so the
#     minted user tokens carry the PUBLIC issuer the gateway requires — no
#     hairpin-NAT, no port-forward, no Keycloak reconfig.
#   - registry + Postgres are reached internally on the compose network.
# Runs once per collective, gated on collectives.seeded_at IN the database — the
# authoritative "already seeded" signal that survives a box rebuild AND a DR
# restore (the old filesystem marker, on the ephemeral root volume, desynced from
# the data and re-seeded → duplicate demo rows). The file marker is kept only as a
# fast-path cache and the no-DATABASE_URL (local) fallback.
set -euo pipefail

SLUG="${1:?seed.sh: slug required}"
HOST="${2:?seed.sh: hostname required}"
TAG="${3:-$(cat /opt/collective/VERSION 2>/dev/null || true)}"
[ -n "$TAG" ] || { echo "seed.sh: no tag given and no /opt/collective/VERSION" >&2; exit 1; }

ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
# ADR-0163 S4: c0 is rehomed to the EDGE channel project; every other
# collective stays on PROD by construction (only c0 is special-cased — same
# rule the Caddy routes files encode). registry/gateway for the collective
# being seeded live on ITS channel project's own default network, so the
# network to run the demo-seed container against depends on which collective
# this is. COLLECTIVE_NETWORK still overrides both, e.g. for tests.
if [ "$SLUG" = c0 ]; then
  NETWORK="${COLLECTIVE_NETWORK:-collective-edge_default}"
else
  NETWORK="${COLLECTIVE_NETWORK:-collective-prod_default}"
fi
# Caddy moved into the shared infra project (compose.infra.yml) — one
# container fronts both channels now, not a per-channel one.
CADDY_CONTAINER="${COLLECTIVE_CADDY_CONTAINER:-collective-infra-caddy-1}"
MARKER_DIR="${COLLECTIVE_STATE_DIR:-/var/lib/collective}"
# shellcheck source=release-lib.sh
. "$(cd "$(dirname "$0")" && pwd)/release-lib.sh"
DS_IMAGE="${COLLECTIVE_DEMO_SEED_IMAGE:-$(release_image demo-seed "$TAG")}"
PG_IMAGE="${COLLECTIVE_POSTGRES_IMAGE:-$(release_image postgres "$TAG")}"
DSN="$(grep -m1 '^DATABASE_URL=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nSEED ABORTED: %s\n' "$*" >&2; exit 1; }

# One-off psql against the live DB (the postgres image carries psql). Used by
# the authoritative seed-idempotency gate. Joins collective-shared as well as
# the channel network — postgres lives on the shared infra network (S2), so the
# bare `postgres` hostname only resolves there (#520; same wiring as the
# demo-seed run below). Without it this query silently returned empty (the
# 2>/dev/null), read as "not seeded", and would re-seed a marker-less box.
db_query() { docker run --rm --network "$NETWORK" --network collective-shared --entrypoint psql "$PG_IMAGE" "$DSN" -tAc "$1" 2>/dev/null | tr -d '[:space:]'; }

command -v docker >/dev/null 2>&1 || die "docker not on PATH"
command -v curl >/dev/null 2>&1   || die "curl not on PATH (needed for the ACME readiness wait)"

# Idempotency gate — the DB is authoritative. A filesystem marker on the box's
# ephemeral root volume desyncs on a rebuild or a DR restore (the data is seeded
# but the marker is gone) and the seed re-runs, duplicating demo rows.
# collectives.seeded_at lives WITH the data (persistent volume + pgBackRest
# restore), so it is the real "already seeded" signal; the file marker stays only
# as a fast-path cache and the no-DB (local) fallback.
marker="$MARKER_DIR/seeded-$SLUG"
if [ -n "$DSN" ]; then
  if [ "$(db_query "SELECT seeded_at IS NOT NULL FROM collectives WHERE slug = '$SLUG'")" = t ]; then
    log "collective $SLUG already seeded (collectives.seeded_at set) — skipping"
    mkdir -p "$MARKER_DIR" 2>/dev/null && : > "$marker" 2>/dev/null || true   # refresh fast-path cache
    exit 0
  elif [ -f "$marker" ]; then
    # Upgrade transition: a prior version already seeded (file marker present)
    # before seeded_at existed. Backfill the authoritative record and skip — never
    # re-seed an already-seeded collective (that was the duplicate-rows bug).
    log "collective $SLUG seeded by a prior version (file marker present) — backfilling collectives.seeded_at, skipping"
    db_query "UPDATE collectives SET seeded_at = now() WHERE slug = '$SLUG' AND seeded_at IS NULL" >/dev/null 2>&1 || true
    exit 0
  fi
elif [ -f "$marker" ]; then
  log "seed marker present ($marker), no DATABASE_URL to confirm — $SLUG assumed seeded, skipping"
  exit 0
fi

step "Demo seed: $SLUG (@ $HOST)"

# Pin the public host to caddy so KC mints the public issuer (see header).
CADDY_IP="$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$CADDY_CONTAINER" 2>/dev/null | tr -d '[:space:]' || true)"
# Guard against more than empty — some Docker versions render an unset/zero-
# value network address as a non-empty placeholder string (e.g. "invalid IP",
# which tr -d '[:space:]' turns into "invalidIP" here) instead of leaving the
# field blank, which would otherwise sail past a plain -n check and get used
# as a real --add-host value.
case "$CADDY_IP" in
  ''|*[!0-9.]*) die "caddy IP resolution returned '$CADDY_IP' ($CADDY_CONTAINER) — not a valid IPv4 address; is the stack up? ($(docker inspect -f '{{json .NetworkSettings.Networks}}' "$CADDY_CONTAINER" 2>&1))" ;;
esac
log "pinned $HOST -> caddy $CADDY_IP (public issuer)"

# Preflight: the 6 demo persona passwords MUST be in the env-file — else demo-seed
# falls back to placeholder passwords and fails with an opaque 401 at token mint.
# Fail loud with the named cause instead (ADR-0112 P6).
_missing=""
for _who in KAI NOOR SAM PRIYA MARCUS JO; do
  grep -q "^DEMO_${_who}_PASSWORD=." "$ENV_FILE" 2>/dev/null || _missing="$_missing DEMO_${_who}_PASSWORD"
done
[ -z "$_missing" ] || die "demo passwords missing from $ENV_FILE:$_missing — run gen-secrets.sh (→ SSM → box env), then redeploy"

# Backdating uses the same DSN read above. Built as an ARRAY so the flag and value
# stay two argv words — a quoted ${DSN:+-db "$DSN"} collapses them into one and
# demo-seed rejects the flag (the seed then fails the whole deploy). See the review note.
db_args=()
if [ -n "$DSN" ]; then db_args=(-db "$DSN"); log "backdating enabled (DATABASE_URL)"; else log "no DATABASE_URL — timestamps will be 'now'"; fi

# Cert-readiness wait: on a fresh box Caddy issues the TLS cert lazily on first
# request, and demo-seed has no retry — so wait (bounded) for the public host to
# answer 200 over HTTPS before the seed's first call (mirrors provision-verify's
# tolerance for a warming cert). --resolve pins to the box's own Caddy
# (127.0.0.1:443) — the same cert the seed container reaches via --add-host. A
# timeout defers the seed; the next deploy tick retries.
step "Waiting for $HOST HTTPS (ACME cert) to be ready"
_ready=false
for _i in $(seq 1 30); do
  _code="$(curl -s -o /dev/null -w '%{http_code}' --max-time 10 --resolve "$HOST:443:127.0.0.1" "https://$HOST/health" 2>/dev/null || true)"
  [ "$_code" = "200" ] && { _ready=true; break; }
  sleep 5
done
$_ready || die "$HOST did not serve 200 over HTTPS within ~150s (ACME cert not ready) — seed deferred; the next deploy retries"
log "$HOST serving HTTPS"

docker pull "$DS_IMAGE" >/dev/null 2>&1 || log "pull $DS_IMAGE failed — using the cached image if present"

# The image's embedded scenario carries collective_id/slug + the canonical
# narrative; --env-file injects DEMO_*_PASSWORD which demo-seed reads to override
# the placeholder passwords. URLs via flags.
#
# Two networks, deliberately: $NETWORK (the channel's own default network) for
# registry/Postgres per the header note; collective-shared for the --add-host
# pin below to actually be reachable — Caddy moved into the shared infra layer
# (ADR-0163 S4), so $CADDY_IP is a collective-shared address. Attaching only
# $NETWORK left the pinned hostname unroutable (dial tcp $CADDY_IP:443: i/o
# timeout) — the container had no path to that IP at all.
docker run --rm --network "$NETWORK" --network collective-shared --env-file "$ENV_FILE" \
  --add-host "$HOST:$CADDY_IP" \
  "$DS_IMAGE" \
    -keycloak "https://$HOST/auth" \
    -gateway  "https://$HOST" \
    -registry "http://registry:7101" \
    "${db_args[@]}" \
  || die "demo-seed failed — $SLUG not seeded (see output above)"

# Record the seed IN the DB (authoritative, travels with the data) + refresh the
# fast-path file cache. The UPDATE is the real idempotency record; the marker is
# just a cheap local shortcut.
[ -n "$DSN" ] && db_query "UPDATE collectives SET seeded_at = now() WHERE slug = '$SLUG' AND seeded_at IS NULL" >/dev/null 2>&1 || true
mkdir -p "$MARKER_DIR"
: > "$marker"
log "seeded $SLUG — collectives.seeded_at set + marker written ($marker)"
