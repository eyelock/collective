#!/usr/bin/env bash
# deploy-infra.sh — bring up / converge the shared INFRA layer on the box
# (ADR-0163, #519): postgres (3 DBs) + Keycloak (own DB, NO realm import) +
# Caddy + the security-scanner (shared, both channels — ADR-0145) + the
# pgBackRest sidecar, on the collective-shared network, with the durable
# volumes external + EBS-backed.
#
# Runs ON THE BOX: from cloud-init on first boot, and from every autoupdate
# tick as an idempotent self-heal (an already-converged layer is a compose
# no-op). Channel deploys (deploy.sh --channel) assume this layer is up and
# never touch it — the infra layer has its OWN lifecycle, deliberately slower
# than the channels'.
#
# Invariants it enforces:
#   - Keycloak NEVER imports realm JSON on the box: compose.infra.yml's base
#     command is plain start-dev and no overlay here adds --import-realm. The
#     restored/live `keycloak` DATABASE is the source of truth for realms
#     (ADR-0163 §6 / the B4 no-import invariant).
#   - Durable state (postgres-data with all three DBs, caddy ACME state) lives
#     in external volumes ensure-data-volumes.sh creates — bind-mounted to the
#     EBS data volume when the box has one (compose.infra.data-volume.yml in
#     COLLECTIVE_INFRA_COMPOSE_OVERLAY), so a box replace never loses data.
#   - The shared network exists before anything joins it (#292 class).
#
# Env knobs (all defaulted for the box):
#   COLLECTIVE_PROD_DIR              script/compose root       (/opt/collective)
#   COLLECTIVE_INFRA_ENV_FILE        infra env-file            (/etc/collective/infra.env)
#   COLLECTIVE_INFRA_COMPOSE_OVERLAY overlays after the base, space-separated
#                                    (default: compose.infra.box.yml; cloud-init
#                                    appends compose.infra.data-volume.yml on a
#                                    data-volume box via the infra env-file's
#                                    COLLECTIVE_INFRA_COMPOSE_OVERLAY line)
#   COLLECTIVE_HEALTH_TIMEOUT        seconds for the health wait (default 300)
set -euo pipefail

PROD_DIR="${COLLECTIVE_PROD_DIR:-/opt/collective}"
INFRA_ENV_FILE="${COLLECTIVE_INFRA_ENV_FILE:-/etc/collective/infra.env}"
HEALTH_TIMEOUT="${COLLECTIVE_HEALTH_TIMEOUT:-300}"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
die()  { printf '\nINFRA DEPLOY ABORTED: %s\n' "$*" >&2; exit 1; }

command -v docker >/dev/null || die "docker not on PATH"
[ -f "$INFRA_ENV_FILE" ] || die "infra env-file missing at $INFRA_ENV_FILE (fetch-secrets.sh --layout split writes it)"
[ -f "$PROD_DIR/compose.infra.yml" ] || die "compose.infra.yml not found in $PROD_DIR"

read_env() { grep -m1 "^$1=" "$INFRA_ENV_FILE" 2>/dev/null | cut -d= -f2- || true; }

# Overlay resolution: explicit env wins, then the infra env-file's own
# COLLECTIVE_INFRA_COMPOSE_OVERLAY line, then the box default.
OVERLAYS="${COLLECTIVE_INFRA_COMPOSE_OVERLAY:-$(read_env COLLECTIVE_INFRA_COMPOSE_OVERLAY)}"
[ -n "$OVERLAYS" ] || OVERLAYS="$PROD_DIR/compose.infra.box.yml"

COMPOSE_ARGS=(-f "$PROD_DIR/compose.infra.yml")
read -ra _overlays <<<"$OVERLAYS"
for _o in ${_overlays[@]+"${_overlays[@]}"}; do
  [ -f "$_o" ] || die "infra overlay not found: $_o"
  COMPOSE_ARGS+=(-f "$_o")
done
# CHANNEL_NETWORKS=split joins these services to each channel's own network.
if [ "$(read_env CHANNEL_NETWORKS)" = split ]; then
  OVERLAYS="$OVERLAYS $PROD_DIR/compose.infra.channel-networks.yml"
  COMPOSE_ARGS+=(-f "$PROD_DIR/compose.infra.channel-networks.yml")
fi
COMPOSE_ARGS+=(-p collective-infra)
dc() { docker compose "${COMPOSE_ARGS[@]}" --env-file "$INFRA_ENV_FILE" "$@"; }

# Image coordinates for the postgres/pgbackrest images this layer runs. Pinned
# in the infra env-file — the infra layer's version is deliberately NOT coupled
# to either channel's DESIRED_VERSION (a channel deploy exports its own tag;
# this layer converges on its own cadence).
export COLLECTIVE_IMAGE_PREFIX="${COLLECTIVE_IMAGE_PREFIX:-$(read_env COLLECTIVE_IMAGE_PREFIX)}"
export COLLECTIVE_IMAGE_TAG="${COLLECTIVE_IMAGE_TAG:-$(read_env COLLECTIVE_IMAGE_TAG)}"
[ -n "$COLLECTIVE_IMAGE_TAG" ] || die "COLLECTIVE_IMAGE_TAG not set (add it to $INFRA_ENV_FILE — the tag whose postgres image this layer runs)"
export INFRA_ENV_FILE

# With a verified manifest stored for this tag, run its digests (ADR-0188).
# shellcheck source=release-lib.sh
. "$(cd "$(dirname "$0")" && pwd)/release-lib.sh"
if [ -f "$(release_manifest_file "$COLLECTIVE_IMAGE_TAG")" ]; then
  _pin="$(mktemp)"
  trap 'rm -f "${_pin:?}"' EXIT
  _files=("$PROD_DIR/compose.infra.yml")
  for _o in ${_overlays[@]+"${_overlays[@]}"}; do _files+=("$_o"); done
  release_pin_overlay "$COLLECTIVE_IMAGE_TAG" "${_files[@]}" >"$_pin" \
    || die "could not pin the images for $COLLECTIVE_IMAGE_TAG"
  COMPOSE_ARGS+=(-f "$_pin")
fi

printf '\ndeploy-infra — infra layer converge (tag %s)\n' "$COLLECTIVE_IMAGE_TAG"

step "Shared network"
"$PROD_DIR/ensure-shared-network.sh"

step "Durable data volumes (collective-infra project)"
COLLECTIVE_PROJECT=collective-infra COLLECTIVE_COMPOSE_OVERLAY="$OVERLAYS" \
  "$PROD_DIR/ensure-data-volumes.sh" \
  || die "could not ensure the infra data volumes — refusing to roll the layer"

# GHCR login — the collective-postgres image is private. Same pattern as
# deploy.sh: token from SSM via the instance role; skipped silently off-box
# (no aws / no token → local images). Without this the very first infra
# converge on a fresh box died 'unauthorized' at pull (#519 rehearsal catch).
if command -v aws >/dev/null 2>&1; then
  GHCR_TOKEN=$(aws ssm get-parameter \
    --region "${AWS_DEFAULT_REGION:-us-east-1}" \
    --name "/collective/prod/GHCR_TOKEN" \
    --with-decryption --query Parameter.Value --output text 2>/dev/null || true)
  if [ -n "$GHCR_TOKEN" ] && [ "$GHCR_TOKEN" != "None" ]; then
    step "GHCR login"
    echo "$GHCR_TOKEN" | docker login ghcr.io -u x-access-token --password-stdin >/dev/null
    ok "authenticated to ghcr.io"
  fi
fi

step "Infra layer (up -d)"
# Read-only archive posture (#519 rehearsal / restore-target boxes): the
# pgBackRest sidecar exists to archive + take backups, which this box's IAM
# forbids — running it is a crash-loop. Park it; restores don't need it
# (restore.sh drives pgbackrest via its own one-shots).
UP_ARGS=(up -d)
export COLLECTIVE_ARCHIVE_MODE=on
if [ "${COLLECTIVE_ARCHIVE_WRITE:-true}" = "false" ]; then
  UP_ARGS+=(--scale pgbackrest=0)
  export COLLECTIVE_ARCHIVE_MODE=off
fi
if ! dc "${UP_ARGS[@]}"; then
  die "compose up failed — inspect 'docker compose -p collective-infra ps'"
fi

# Health wait: postgres + keycloak + security-scanner have healthchecks; caddy
# is running-only. pgbackrest is reported non-fatally (ADR-0108 — its sidecar
# takes minutes on a fresh repo and must never wedge the layer converge).
step "Health wait (timeout ${HEALTH_TIMEOUT}s)"
deadline=$(( $(date +%s) + HEALTH_TIMEOUT ))
for svc in postgres keycloak security-scanner; do
  while :; do
    h="$(dc ps --format '{{.Service}} {{.Health}}' 2>/dev/null | awk -v s="$svc" '$1==s{print $2}')"
    [ "$h" = "healthy" ] && { ok "$svc healthy"; break; }
    [ "$(date +%s)" -ge "$deadline" ] && die "$svc not healthy after ${HEALTH_TIMEOUT}s (state='$h')"
    sleep 5
  done
done
c_state="$(dc ps --format '{{.Service}} {{.State}}' 2>/dev/null | awk '$1=="caddy"{print $2}')"
[ "$c_state" = "running" ] && ok "caddy running" || die "caddy state='$c_state' — not running"
pgb="$(dc ps --format '{{.Service}} {{.Health}}' 2>/dev/null | awk '$1=="pgbackrest"{print $2}')"
log "pgbackrest health: ${pgb:-absent} (non-fatal — sidecar bootstraps async; the deploy verify gate asserts the stanza)"

ok "infra layer converged (postgres + keycloak healthy, caddy fronting, no realm import)"
