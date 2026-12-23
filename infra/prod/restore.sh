#!/usr/bin/env bash
# Collective — restore tooling (ADR-0076 B2 slice 4).
#
# Rebuilds the database from the pgBackRest archive: fetches the backup set
# from the repo (the S3-compatible bucket), restores it into the postgres
# volume, replays WAL to the target — latest by default, or an exact time —
# promotes, and verifies. Runs ON the box, like deploy.sh; also the heart of
# the DR restore drill (docs/runbooks/data/restore-drill.md).
#
#   restore.sh <tag>                                    restore to end of archived WAL
#   restore.sh <tag> --time "2026-06-07 14:00:00+00"    point-in-time restore
#   restore.sh <tag> --yes                              skip the confirmation prompt
#
# <tag> pins the collective-postgres image (it carries pgbackrest + its
# config): use the release currently deployed — or, on a fresh box, the
# release you are about to deploy. Restore brings ONLY postgres back; run
# `deploy.sh <tag>` afterwards to roll the full stack. Its goose-up
# fast-forwards the restored schema when the archive predates the release —
# forward-only migrations (ADR-0076) make that always safe.
#
# DESTRUCTIVE: the current contents of the postgres data volume are replaced
# by the archive. There is no undo other than the archive itself.
set -euo pipefail

# --- configuration (overridable via env on the box) --------------------------
PROD_DIR="${COLLECTIVE_PROD_DIR:-/opt/collective}"
COMPOSE_FILE="${COLLECTIVE_COMPOSE_FILE:-$PROD_DIR/compose.yml}"
COMPOSE_OVERLAY="${COLLECTIVE_COMPOSE_OVERLAY:-}"           # e.g. the drill overlay
ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
IMAGE_PREFIX="${COLLECTIVE_IMAGE_PREFIX:-ghcr.io/eyelock/collective-}"
ENSURE_VOLUMES="${COLLECTIVE_ENSURE_VOLUMES:-$PROD_DIR/ensure-data-volumes.sh}"  # #292/ADR-0130 external-volume bootstrap
RESTORE_TIMEOUT="${COLLECTIVE_RESTORE_TIMEOUT:-1800}"       # seconds for replay + promote
POLL_INTERVAL=5
STANZA=collective

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; }
die()  { printf '\nRESTORE ABORTED: %s\n' "$*" >&2; exit 1; }

usage() {
  cat >&2 <<'EOF'
usage:
  restore.sh <tag>                                  restore to end of archived WAL
  restore.sh <tag> --time "YYYY-MM-DD HH:MM:SS+TZ"  point-in-time restore
  restore.sh <tag> --yes                            skip the confirmation prompt
EOF
  exit 2
}

# --- argument parsing --------------------------------------------------------
TAG=""
TARGET_TIME=""
ASSUME_YES=false
while [ $# -gt 0 ]; do
  case "$1" in
    --time) TARGET_TIME="${2:-}"; [ -n "$TARGET_TIME" ] || usage; shift 2 ;;
    --yes)  ASSUME_YES=true; shift ;;
    -h|--help) usage ;;
    -*) die "unknown flag: $1" ;;
    *) [ -z "$TAG" ] || usage; TAG="$1"; shift ;;
  esac
done
[ -n "$TAG" ] || usage

export COLLECTIVE_IMAGE_PREFIX="$IMAGE_PREFIX"
export COLLECTIVE_IMAGE_TAG="$TAG"
# COLLECTIVE_COMPOSE_OVERLAY may hold several space-separated overlay paths,
# layered in order after the base compose file.
COMPOSE_ARGS=(-f "$COMPOSE_FILE")
read -ra _overlays <<<"$COMPOSE_OVERLAY"
for _o in "${_overlays[@]}"; do COMPOSE_ARGS+=(-f "$_o"); done
dc() { docker compose "${COMPOSE_ARGS[@]}" --env-file "$ENV_FILE" "$@"; }
# pgbackrest invocations run in the sidecar service's container (same image +
# config as the stack) with --no-deps so they work while postgres is down.
pgb() { dc run --rm --no-deps pgbackrest pgbackrest --stanza="$STANZA" "$@"; }

# --- preflight ---------------------------------------------------------------
step "Preflight"
[ -f "$COMPOSE_FILE" ] || die "compose file not found at $COMPOSE_FILE"
[ -f "$ENV_FILE" ]     || die "env-file not found at $ENV_FILE"
command -v docker >/dev/null || die "docker not on PATH"
docker compose version >/dev/null 2>&1 || die "docker compose plugin not available"
if [ -n "$TARGET_TIME" ]; then
  log "mode: point-in-time restore to '$TARGET_TIME'"
else
  log "mode: restore to end of archived WAL (latest)"
fi
log "images: ${IMAGE_PREFIX}postgres:${TAG}"
log "compose: $COMPOSE_FILE${COMPOSE_OVERLAY:+ + $COMPOSE_OVERLAY}"
log "env-file: $ENV_FILE"

# --- ensure durable data volumes (#292 / ADR-0130) ---------------------------
# The durable volumes are `external: true` in compose.yml, so compose never
# creates them. On a fresh DR-restore box the postgres-data volume must exist
# before the first compose command mounts it (pgb runs in the pgbackrest service,
# which mounts postgres-data). On an established box this is a no-op.
if [ -x "$ENSURE_VOLUMES" ]; then
  step "Ensure durable data volumes"
  COLLECTIVE_COMPOSE_OVERLAY="$COMPOSE_OVERLAY" "$ENSURE_VOLUMES" \
    || die "could not ensure the external data volumes — refusing to restore"
else
  log "no $ENSURE_VOLUMES — assuming the external data volumes already exist"
fi

step "Fetch archive info (proves repo reachable + credentials + cipher pass)"
pgb info || die "pgbackrest info failed — repo unreachable or PGBACKREST_* env wrong"

# --- confirmation ------------------------------------------------------------
if ! $ASSUME_YES; then
  printf '\n  This REPLACES the current database with the archive shown above.\n'
  printf "  Type 'restore' to continue: "
  read -r answer
  [ "$answer" = "restore" ] || die "not confirmed"
fi

# --- stop the stack ----------------------------------------------------------
step "Stop the stack"
dc down --remove-orphans
ok "stack down (volumes preserved)"

# An uncleanly-stopped postgres leaves postmaster.pid in the data volume, and
# pgbackrest correctly refuses to delta-restore over what looks like a running
# cluster (#519 cert catch #9). The stack is down (dc down above), so any pid
# file here is stale by construction — remove it via a one-shot in the same
# pgbackrest service (it mounts postgres-data; no new image or mount needed).
dc run --rm --no-deps --entrypoint rm pgbackrest -f /var/lib/postgresql/data/postmaster.pid \
  || die "could not clear stale postmaster.pid from the data volume"

# --- restore -----------------------------------------------------------------
step "Restore the backup set into the postgres volume"
restore_args=(--delta)
if [ -n "$TARGET_TIME" ]; then
  restore_args+=(--type=time --target="$TARGET_TIME" --target-action=promote)
fi
pgb "${restore_args[@]}" restore \
  || die "pgbackrest restore failed — data volume may be partial; re-run restore"
ok "backup set restored; recovery settings written"

# --- replay + promote --------------------------------------------------------
step "Start postgres — replay WAL to target, then promote (timeout ${RESTORE_TIMEOUT}s)"
dc up -d postgres

deadline=$(($(date +%s) + RESTORE_TIMEOUT))
until dc exec -T postgres pg_isready -q -U collective 2>/dev/null; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    dc logs --tail 40 postgres >&2 || true
    die "postgres did not accept connections in ${RESTORE_TIMEOUT}s — see logs above"
  fi
  log "replaying WAL..."
  sleep "$POLL_INTERVAL"
done
until [ "$(dc exec -T postgres psql -U collective -d postgres -Atc 'select pg_is_in_recovery()' 2>/dev/null)" = "f" ]; do
  if [ "$(date +%s)" -ge "$deadline" ]; then
    dc logs --tail 40 postgres >&2 || true
    die "postgres still in recovery after ${RESTORE_TIMEOUT}s — see logs above"
  fi
  log "waiting for promotion..."
  sleep "$POLL_INTERVAL"
done
ok "recovery complete — promoted, accepting writes"

# --- verify ------------------------------------------------------------------
step "Verify the restored database"
# Topology-aware (#519): a pre-split cluster has ONE app database (collective);
# the split cluster has collective_prod + collective_edge + keycloak (its own
# DB carrying the realms — the identity data whose loss is the silent
# false-pass, see compose.infra.yml's ELEVATED seam). Detect which shape came
# back and verify accordingly — a split restore that silently lacked keycloak
# would boot channels no member can log into.
_dbs="$(dc exec -T postgres psql -U collective -d postgres -Atc \
  "select string_agg(datname, ' ') from pg_database where datname in ('collective','collective_prod','collective_edge','keycloak')")" \
  || die "cannot list restored databases — cluster unreadable"
verify_app_db() {  # verify_app_db DBNAME
  dc exec -T postgres psql -U collective -d "$1" -Atc "
    select '[$1] schema version  ' || coalesce(max(version_id)::text, '(none)') from goose_db_version
    union all
    select '[$1] partners        ' || count(*)::text from partners
    union all
    select '[$1] interactions    ' || count(*)::text from interactions
    union all
    select '[$1] data as of      ' || coalesce(max(occurred_at)::text, '(no interactions)') from interactions;
  " | sed 's/^/  /' || die "verification queries failed in $1 — restored schema unreadable"
}
case " $_dbs " in
  *" collective_prod "*)
    [ "${_dbs#*keycloak}" != "$_dbs" ] || die "split cluster restored WITHOUT the keycloak database — realms/logins are missing (the ELEVATED ADR-0163 seam); do not proceed"
    verify_app_db collective_prod
    verify_app_db collective_edge
    _realms="$(dc exec -T postgres psql -U collective -d keycloak -Atc \
      "select count(*) from realm" 2>/dev/null | tr -d '[:space:]' || echo 0)"
    [ "${_realms:-0}" -ge 2 ] || die "keycloak database restored but has only ${_realms:-0} realm(s) — expected master + tenant realms; member logins would be gone"
    log "keycloak: $_realms realms restored (identity data intact)"
    ;;
  *" collective "*)
    verify_app_db collective
    ;;
  *)
    die "restored cluster has neither 'collective' nor 'collective_prod' — wrong backup set?"
    ;;
esac

# The restored cluster runs on a new timeline; prove it archives again so the
# PITR window continues from here. SKIPPED for a read-only DR drill: it has
# read-only repo access on purpose (a drill must never write its throwaway WAL
# into the production backup chain), so this check cannot — and should not — pass.
if [ "${RESTORE_SKIP_ARCHIVE_CHECK:-0}" = 1 ]; then
  log "skipping post-restore archive check (RESTORE_SKIP_ARCHIVE_CHECK=1 — read-only drill; restored cluster is intentionally NOT archiving to the repo)"
else
  step "Verify archiving from the restored cluster (pgbackrest check)"
  pgb check || die "post-restore check failed — new-timeline WAL is not reaching the repo"
  ok "restored cluster is archiving"
fi

# Release the restore-first hold (#519): a box stood up with awaiting_restore
# holds its channel deploys until data (incl. the keycloak realms the gateways
# need) is restored. This successful restore IS that moment — clear the marker
# so the next autoupdate tick converges both channels. No-op everywhere else.
if [ -f /var/lib/collective/awaiting-restore ]; then
  rm -f /var/lib/collective/awaiting-restore
  log "awaiting-restore marker cleared — the autoupdate timer will deploy both channels on its next tick"
fi

# --- summary -----------------------------------------------------------------
step "Summary"
if [ -n "$TARGET_TIME" ]; then
  ok "RESTORE to '$TARGET_TIME' complete"
else
  ok "RESTORE to latest complete"
fi
log "next: deploy.sh $TAG   (rolls the full stack; goose-up fast-forwards the schema)"
