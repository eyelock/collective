#!/usr/bin/env bash
# migrate-keycloak-to-postgres.sh — one-time H2 → Postgres cutover for Keycloak
# (ADR-0123). Runs ON THE BOX. Moves the realms + member accounts/credentials
# Keycloak accumulated in its embedded H2 file store (the keycloak-data volume)
# into the `keycloak` schema of the app Postgres, so they ride the same
# pgBackRest stream (ADR-0108) instead of being backed up by nothing.
#
# This is an OPERATIONAL, ONE-SHOT migration — not part of any deploy. It is
# DESTRUCTIVE-ADJACENT (it writes the identity store) and runs against live
# member credentials, so it is phased, guarded, and idempotent-by-refusal. The
# H2 volume is NEVER deleted here — retirement is a separate, explicit step in
# the runbook once member logins are verified on Postgres.
#
#   migrate-keycloak-to-postgres.sh export    stop H2 Keycloak, dump realms+users to a dir
#   migrate-keycloak-to-postgres.sh import    load the dump into the Postgres `keycloak` schema
#   migrate-keycloak-to-postgres.sh verify    assert realms + users landed in Postgres
#   migrate-keycloak-to-postgres.sh all       export → import → verify, back to back
#   --force        overwrite a non-empty export dir / re-import over existing realms
#   --dry-run      print what each phase would do; touch nothing
#
# Recommended sequence is in docs/runbooks/change/keycloak-postgres-migration.md. The
# short version (no lost registrations, defined downtime window):
#   1) export                              (H2 Keycloak stops; this is the last H2 state)
#   2) deploy the ADR-0123 release         (migrate creates the schema; KC comes up PG-backed, empty)
#   3) import && verify                    (loads PG from the dump; realms back)
set -euo pipefail

# --- configuration (overridable via env on the box) --------------------------
ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
NETWORK="${COLLECTIVE_NETWORK:-collective-prod_default}"
KC_IMAGE="${COLLECTIVE_KEYCLOAK_IMAGE:-quay.io/keycloak/keycloak:24.0}"
KC_CONTAINER="${COLLECTIVE_KEYCLOAK_CONTAINER:-collective-prod-keycloak-1}"
KC_DATA_VOLUME="${COLLECTIVE_KEYCLOAK_DATA_VOLUME:-collective-prod_keycloak-data}"
PG_CONTAINER="${COLLECTIVE_POSTGRES_CONTAINER:-collective-prod-postgres-1}"
PG_DB="${COLLECTIVE_PG_DB:-collective}"
PG_USER="${COLLECTIVE_PG_USER:-collective}"
PG_SCHEMA="${COLLECTIVE_KC_SCHEMA:-keycloak}"
EXPORT_DIR="${COLLECTIVE_KC_EXPORT_DIR:-/var/lib/collective/keycloak-h2-export}"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
die()  { printf '\nMIGRATE-KC ABORTED: %s\n' "$*" >&2; exit 1; }

# --- argument parsing --------------------------------------------------------
PHASE=""
FORCE=false
DRY_RUN=false
while [ $# -gt 0 ]; do
  case "$1" in
    export|import|verify|all) PHASE="$1" ;;
    --force)   FORCE=true ;;
    --dry-run) DRY_RUN=true ;;
    -h|--help) sed -n '2,30p' "$0"; exit 0 ;;
    *) die "unknown argument: $1 (use export | import | verify | all [--force] [--dry-run])" ;;
  esac
  shift
done
[ -n "$PHASE" ] || die "a phase is required: export | import | verify | all"

run() { if $DRY_RUN; then printf '  DRY-RUN %s\n' "$*"; else "$@"; fi; }

# --- shared preflight --------------------------------------------------------
command -v docker >/dev/null 2>&1 || die "docker not on PATH"
docker network inspect "$NETWORK" >/dev/null 2>&1 \
  || die "compose network '$NETWORK' not found — is the stack up? (override COLLECTIVE_NETWORK)"

pg_password() {
  local p; p="$(grep -m1 '^POSTGRES_PASSWORD=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)"
  [ -n "$p" ] || die "POSTGRES_PASSWORD not found in $ENV_FILE"
  printf '%s' "$p"
}

# One-off psql inside the running postgres container (it carries psql + owns the DB).
psql_q() { docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_DB" -Atc "$1"; }

# --- export: dump H2 realms+users to a host dir ------------------------------
# Keycloak's embedded H2 is single-writer: the running server holds the file
# lock, so the export container can only open it once the stack's Keycloak is
# stopped. `export --users realm_file` writes each realm WITH its users and
# credential hashes (the whole point — member passwords must survive the move).
do_export() {
  step "Export realms + users from H2 (volume: $KC_DATA_VOLUME)"
  docker volume inspect "$KC_DATA_VOLUME" >/dev/null 2>&1 \
    || die "H2 volume '$KC_DATA_VOLUME' not found — nothing to export (override COLLECTIVE_KEYCLOAK_DATA_VOLUME)"

  if [ -d "$EXPORT_DIR" ] && [ -n "$(ls -A "$EXPORT_DIR" 2>/dev/null || true)" ]; then
    $FORCE || die "export dir $EXPORT_DIR is not empty — re-run with --force to overwrite (a stale dump must never be re-imported by mistake)"
    log "export dir not empty; --force given, overwriting"
    run rm -rf "${EXPORT_DIR:?}/"*
  fi
  run mkdir -p "$EXPORT_DIR"

  log "stopping the running Keycloak ($KC_CONTAINER) to release the H2 file lock"
  log "  → member logins are briefly DOWN until the import + restart completes (planned window)"
  run docker stop "$KC_CONTAINER" || die "could not stop $KC_CONTAINER (override COLLECTIVE_KEYCLOAK_CONTAINER)"

  log "running throwaway exporter against the H2 volume"
  run docker run --rm \
    -v "$KC_DATA_VOLUME":/opt/keycloak/data \
    -v "$EXPORT_DIR":/export \
    "$KC_IMAGE" \
    export --dir /export --users realm_file

  if ! $DRY_RUN; then
    local realms; realms="$(ls "$EXPORT_DIR"/*-realm.json 2>/dev/null | wc -l | tr -d ' ')"
    [ "$realms" -gt 0 ] || die "exporter wrote no *-realm.json files to $EXPORT_DIR — check the volume holds an H2 store"
    ok "exported $realms realm file(s) to $EXPORT_DIR"
  fi
}

# --- import: load the dump into the Postgres `keycloak` schema ---------------
# Runs a throwaway Keycloak configured for Postgres (KC_DB=postgres + the
# `keycloak` schema) and imports the dump. The schema is normally created by the
# migrate one-shot of the ADR-0123 release; we also assert it here so `import`
# is safe to run before OR after that release is deployed.
do_import() {
  step "Import realms + users into Postgres (schema: $PG_SCHEMA, db: $PG_DB)"
  [ -d "$EXPORT_DIR" ] && [ -n "$(ls -A "$EXPORT_DIR" 2>/dev/null || true)" ] \
    || die "export dir $EXPORT_DIR is empty — run the export phase first"

  local pw; pw="$(pg_password)"

  log "ensuring the $PG_SCHEMA schema exists"
  run psql_q "CREATE SCHEMA IF NOT EXISTS $PG_SCHEMA AUTHORIZATION $PG_USER" >/dev/null

  if ! $DRY_RUN; then
    # Refuse to double-import unless forced: if realms already exist in PG, a
    # second import could clobber state changed since (a member who reset a
    # password on the new store).
    local has_realm_tbl existing=0
    has_realm_tbl="$(psql_q "SELECT to_regclass('$PG_SCHEMA.realm') IS NOT NULL" 2>/dev/null || echo f)"
    if [ "$has_realm_tbl" = "t" ]; then
      existing="$(psql_q "SELECT count(*) FROM $PG_SCHEMA.realm WHERE name <> 'master'" 2>/dev/null || echo 0)"
    fi
    if [ "${existing:-0}" -gt 0 ]; then
      $FORCE || die "Postgres $PG_SCHEMA already holds $existing non-master realm(s) — refusing to re-import. Use --force only if you are sure the dump is authoritative."
      log "non-master realms already present; --force given, importing with override"
    fi
  fi

  log "running throwaway importer into Postgres"
  run docker run --rm --network "$NETWORK" \
    -v "$EXPORT_DIR":/export:ro \
    -e KC_DB=postgres \
    -e KC_DB_URL=jdbc:postgresql://postgres:5432/"$PG_DB" \
    -e KC_DB_USERNAME="$PG_USER" \
    -e KC_DB_PASSWORD="$pw" \
    -e KC_DB_SCHEMA="$PG_SCHEMA" \
    "$KC_IMAGE" \
    import --dir /export --override true

  ok "import complete"
  log "restart the stack's Keycloak so it serves from Postgres:"
  log "  docker compose -f /opt/collective/compose.yml --env-file $ENV_FILE up -d keycloak"
}

# --- verify: assert realms + users landed in Postgres ------------------------
do_verify() {
  step "Verify realms + users in Postgres ($PG_SCHEMA)"
  local has_realm_tbl; has_realm_tbl="$(psql_q "SELECT to_regclass('$PG_SCHEMA.realm') IS NOT NULL" 2>/dev/null || echo f)"
  [ "$has_realm_tbl" = "t" ] || die "$PG_SCHEMA.realm does not exist — has Keycloak ever run against Postgres? (import not done)"

  local realms users
  realms="$(psql_q "SELECT string_agg(name, ', ' ORDER BY name) FROM $PG_SCHEMA.realm" 2>/dev/null || true)"
  users="$(psql_q "SELECT count(*) FROM $PG_SCHEMA.user_entity" 2>/dev/null || echo 0)"
  log "realms in Postgres: ${realms:-<none>}"
  log "user_entity rows:   ${users:-0}"

  case ",${realms//, /,}," in
    *,master,*) : ;;
    *) die "the 'master' realm is missing — Keycloak did not initialise its schema correctly" ;;
  esac
  [ "${users:-0}" -gt 0 ] || log "WARNING: zero users found — expected if no members were ever provisioned, suspicious otherwise"
  ok "Keycloak data is present in Postgres and rides pgBackRest from here on"
  log "Member-login smoke + H2 volume retirement: see docs/runbooks/change/keycloak-postgres-migration.md"
}

# --- dispatch ----------------------------------------------------------------
$DRY_RUN && log "DRY-RUN: no containers stopped, no data written"
case "$PHASE" in
  export) do_export ;;
  import) do_import ;;
  verify) do_verify ;;
  all)    do_export; do_import; do_verify ;;
esac

step "Done ($PHASE)"
