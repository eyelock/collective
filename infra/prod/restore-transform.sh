#!/usr/bin/env bash
# restore-transform.sh — turn a PHYSICALLY RESTORED single-stack `collective`
# database into the ADR-0163 §5 split shape (ADR-0163 S5 / Phase D1, the
# CHECKPOINT design). Runs ON THE BOX, AFTER restore.sh has replayed WAL and
# promoted, and BEFORE deploy.sh brings up either channel.
#
# WHY this exists: pgBackRest's repo is the OLD single-stack topology (one
# `collective` database holding the app tables AND the `keycloak` schema,
# ADR-0123). A physical restore brings back exactly that — one DB named
# `collective`. It does NOT bring back the split shape (collective_prod /
# collective_edge / keycloak as separate databases) because
# postgres/initdb-multi-db.sh only runs against a FRESH volume, and a restored
# volume is never fresh (see the PHASE-D SEAM comments in compose.infra.yml
# and initdb-multi-db.sh). This script is the missing step between them.
#
# THE IDENTITY-SAFETY CRUX: step `extract-keycloak` moves the `keycloak`
# schema (realms, users, credentials — ADR-0123) out of `collective` into its
# own `keycloak` database, landing it in `public` (matching compose.infra.yml,
# which configures Keycloak with NO KC_DB_SCHEMA against database `keycloak`).
# Get this step wrong — drop rows, wrong schema, wrong database — and every
# member is locked out while the app still looks green (the FALSE PASS
# compose.infra.yml's ELEVATED comment warns about). `verify` and the caller's
# post-deploy Keycloak-DB login proof both exist to catch that.
#
#   restore-transform.sh rename            collective -> collective_prod
#   restore-transform.sh extract-keycloak  keycloak schema -> its own `keycloak` DB
#   restore-transform.sh create-edge       fresh, empty collective_edge (channel migrate seeds it)
#   restore-transform.sh verify            assert the split landed correctly
#   restore-transform.sh all               rename -> extract-keycloak -> create-edge -> verify
#   --force      overwrite/re-run a step whose target already exists
#   --dry-run    print what each phase would do; touch nothing
#
# This is DESTRUCTIVE-ADJACENT (renames/drops a database) and phased,
# guarded, and idempotent-by-refusal, matching migrate-keycloak-to-postgres.sh
# in this directory. It does not delete the restored data outright — the old
# `keycloak` schema is dropped from collective_prod only AFTER a verified copy
# lands in the new `keycloak` database (extract-keycloak's own internal order).
set -euo pipefail

# --- configuration (overridable via env; matches migrate-keycloak-to-postgres.sh) ---
PG_CONTAINER="${COLLECTIVE_POSTGRES_CONTAINER:-collective-infra-postgres-1}"
PG_USER="${COLLECTIVE_PG_USER:-collective}"
PG_OLD_DB="${COLLECTIVE_OLD_DB:-collective}"           # the name the archive restores as
PG_PROD_DB="${COLLECTIVE_PROD_DB:-collective_prod}"
PG_EDGE_DB="${COLLECTIVE_EDGE_DB:-collective_edge}"
PG_KEYCLOAK_DB="${COLLECTIVE_KEYCLOAK_DB:-keycloak}"
KC_SCHEMA="${COLLECTIVE_KC_SCHEMA:-keycloak}"
DUMP_DIR="${COLLECTIVE_TRANSFORM_DUMP_DIR:-/var/lib/collective/restore-transform}"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
die()  { printf '\nTRANSFORM ABORTED: %s\n' "$*" >&2; exit 1; }

# --- argument parsing --------------------------------------------------------
PHASE=""
FORCE=false
DRY_RUN=false
while [ $# -gt 0 ]; do
  case "$1" in
    rename|extract-keycloak|create-edge|verify|all) PHASE="$1" ;;
    --force)   FORCE=true ;;
    --dry-run) DRY_RUN=true ;;
    -h|--help) sed -n '2,32p' "$0"; exit 0 ;;
    *) die "unknown argument: $1 (use rename|extract-keycloak|create-edge|verify|all [--force] [--dry-run])" ;;
  esac
  shift
done
[ -n "$PHASE" ] || die "a phase is required: rename | extract-keycloak | create-edge | verify | all"

run() { if $DRY_RUN; then printf '  DRY-RUN %s\n' "$*"; else "$@"; fi; }

# --- shared preflight --------------------------------------------------------
command -v docker >/dev/null 2>&1 || die "docker not on PATH"
docker inspect "$PG_CONTAINER" >/dev/null 2>&1 \
  || die "postgres container '$PG_CONTAINER' not found — is the infra layer up? (override COLLECTIVE_POSTGRES_CONTAINER)"

# One-off psql against a NAMED database inside the running postgres container.
psql_q() { docker exec -i "$PG_CONTAINER" psql -v ON_ERROR_STOP=1 -U "$PG_USER" -d "$1" -Atc "$2"; }
db_exists() { [ "$(psql_q postgres "SELECT 1 FROM pg_database WHERE datname='$1'" 2>/dev/null)" = "1" ]; }

# --- rename: collective -> collective_prod -----------------------------------
# ALTER DATABASE RENAME requires zero other connections to the source DB —
# refuse (don't force-terminate silently) unless --force, since a stray
# connection at this point in the sequence is itself a signal something is
# wrong (restore.sh brought up ONLY postgres; nothing else should be
# connected yet).
do_rename() {
  step "Rename $PG_OLD_DB -> $PG_PROD_DB"
  db_exists "$PG_PROD_DB" && { $FORCE || die "$PG_PROD_DB already exists — refusing to rename over it (use --force to drop it first, only if you are SURE it's not real data)"; }
  db_exists "$PG_OLD_DB" || die "source database '$PG_OLD_DB' not found — did restore.sh actually run first?"

  local conns
  conns="$(psql_q postgres "SELECT count(*) FROM pg_stat_activity WHERE datname='$PG_OLD_DB' AND pid <> pg_backend_pid()" 2>/dev/null || echo 0)"
  if [ "${conns:-0}" != 0 ]; then
    $FORCE || die "$conns other connection(s) to '$PG_OLD_DB' — refusing to rename a database still in use. Stop every service but postgres, or pass --force to terminate them."
    log "$conns connection(s) present; --force given, terminating them"
    run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc \
      "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname='$PG_OLD_DB' AND pid <> pg_backend_pid()" >/dev/null
  fi

  if $FORCE && db_exists "$PG_PROD_DB"; then
    log "$PG_PROD_DB already exists; --force given, dropping it first"
    run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc "DROP DATABASE $PG_PROD_DB" >/dev/null
  fi

  run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc "ALTER DATABASE $PG_OLD_DB RENAME TO $PG_PROD_DB" >/dev/null
  $DRY_RUN || db_exists "$PG_PROD_DB" || die "rename ran but $PG_PROD_DB does not exist — aborting before anything else touches it"
  ok "$PG_OLD_DB is now $PG_PROD_DB"
}

# --- extract-keycloak: keycloak schema (in collective_prod) -> its own DB ----
# Order matters for safety: dump -> create+restore into the NEW db -> verify
# row counts match -> ONLY THEN drop the schema from collective_prod. A
# failure at any step before the final drop leaves collective_prod's copy of
# the keycloak schema intact as the fallback.
do_extract_keycloak() {
  step "Extract '$KC_SCHEMA' schema from $PG_PROD_DB into its own '$PG_KEYCLOAK_DB' database"
  db_exists "$PG_PROD_DB" || die "$PG_PROD_DB not found — run the 'rename' phase first"
  local has_schema
  has_schema="$(psql_q "$PG_PROD_DB" "SELECT 1 FROM information_schema.schemata WHERE schema_name='$KC_SCHEMA'" 2>/dev/null || true)"
  [ "$has_schema" = "1" ] || { $FORCE && { ok "no '$KC_SCHEMA' schema in $PG_PROD_DB — already extracted (or archive predates ADR-0123); nothing to do"; return 0; }; die "no '$KC_SCHEMA' schema in $PG_PROD_DB — already extracted, or this archive predates ADR-0123 (nothing to move)"; }

  if db_exists "$PG_KEYCLOAK_DB"; then
    $FORCE || die "$PG_KEYCLOAK_DB already exists — refusing to overwrite (use --force if you are SURE it holds nothing worth keeping)"
    log "$PG_KEYCLOAK_DB already exists; --force given, dropping it first"
    run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc "DROP DATABASE $PG_KEYCLOAK_DB" >/dev/null
  fi

  run docker exec -i "$PG_CONTAINER" mkdir -p "$DUMP_DIR"
  local dumpfile="$DUMP_DIR/keycloak-schema.dump"

  log "dumping schema '$KC_SCHEMA' from $PG_PROD_DB (custom format, to $dumpfile inside the container)"
  run docker exec -i "$PG_CONTAINER" pg_dump -U "$PG_USER" -d "$PG_PROD_DB" -n "$KC_SCHEMA" -F c -f "$dumpfile"

  log "creating empty database $PG_KEYCLOAK_DB (owner $PG_USER)"
  run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc "CREATE DATABASE $PG_KEYCLOAK_DB OWNER $PG_USER" >/dev/null

  # The new DB's default `public` schema must go FIRST, or the restored
  # `keycloak` schema can never be renamed onto that name (rename target must
  # not already exist) — this is the schema-remap trick: restore into a DB
  # whose `public` slot is empty, then rename the restored schema into it.
  log "dropping the new DB's default empty 'public' schema (clears the rename target)"
  run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_KEYCLOAK_DB" -Atc "DROP SCHEMA public" >/dev/null

  log "restoring the dump into $PG_KEYCLOAK_DB (lands as schema '$KC_SCHEMA', same name as the dump)"
  run docker exec -i "$PG_CONTAINER" pg_restore -U "$PG_USER" -d "$PG_KEYCLOAK_DB" --no-owner --role="$PG_USER" "$dumpfile"

  log "renaming schema '$KC_SCHEMA' -> 'public' inside $PG_KEYCLOAK_DB (matches compose.infra.yml: Keycloak targets DB '$PG_KEYCLOAK_DB' with NO KC_DB_SCHEMA, i.e. public)"
  run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_KEYCLOAK_DB" -Atc "ALTER SCHEMA $KC_SCHEMA RENAME TO public" >/dev/null

  if ! $DRY_RUN; then
    local old_realms new_realms old_users new_users
    old_realms="$(psql_q "$PG_PROD_DB" "SELECT count(*) FROM $KC_SCHEMA.realm")"
    new_realms="$(psql_q "$PG_KEYCLOAK_DB" "SELECT count(*) FROM public.realm")"
    old_users="$(psql_q "$PG_PROD_DB" "SELECT count(*) FROM $KC_SCHEMA.user_entity")"
    new_users="$(psql_q "$PG_KEYCLOAK_DB" "SELECT count(*) FROM public.user_entity")"
    [ "$old_realms" = "$new_realms" ] || die "row-count mismatch after copy: realm old=$old_realms new=$new_realms — NOT dropping the source schema; investigate before re-running"
    [ "$old_users" = "$new_users" ]   || die "row-count mismatch after copy: user_entity old=$old_users new=$new_users — NOT dropping the source schema; investigate before re-running"
    ok "row counts match ($new_realms realms, $new_users users) — safe to drop the source schema"
  fi

  log "dropping the now-redundant '$KC_SCHEMA' schema from $PG_PROD_DB (identity now lives in its own DB, per ADR-0163 §5)"
  run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d "$PG_PROD_DB" -Atc "DROP SCHEMA $KC_SCHEMA CASCADE" >/dev/null

  ok "Keycloak data now lives in its own '$PG_KEYCLOAK_DB' database, public schema"
}

# --- create-edge: fresh, empty collective_edge -------------------------------
# Deliberately NOT a copy of anything restored — problem 3's reconciliation
# decision (see the checkpoint note) is to reseed c0 fresh rather than try to
# reconcile a restored c0 app-data slice against the (shared, restored) c0
# Keycloak realm. The edge channel's own migrate one-shot (compose.channel.yml)
# creates the schema; seed-c0.sh/seed.sh populate it after deploy.sh brings the
# edge channel up. This phase only guarantees the empty database exists.
do_create_edge() {
  step "Create fresh, empty $PG_EDGE_DB"
  if db_exists "$PG_EDGE_DB"; then
    $FORCE || { ok "$PG_EDGE_DB already exists — leaving it as-is (idempotent; pass --force to recreate empty)"; return 0; }
    log "$PG_EDGE_DB already exists; --force given, dropping and recreating empty"
    run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc "DROP DATABASE $PG_EDGE_DB" >/dev/null
  fi
  run docker exec -i "$PG_CONTAINER" psql -U "$PG_USER" -d postgres -Atc "CREATE DATABASE $PG_EDGE_DB OWNER $PG_USER" >/dev/null
  ok "$PG_EDGE_DB created empty — edge channel's own migrate + seed-c0.sh populate it"
}

# --- verify: assert the split landed correctly -------------------------------
do_verify() {
  step "Verify the split landed (three databases, keycloak intact, old name gone)"
  local fails=0
  if db_exists "$PG_OLD_DB"; then log "FAIL: '$PG_OLD_DB' still exists — rename did not complete"; fails=$((fails+1)); else log "OK: '$PG_OLD_DB' no longer exists"; fi
  if db_exists "$PG_PROD_DB"; then log "OK: '$PG_PROD_DB' exists"; else log "FAIL: '$PG_PROD_DB' missing"; fails=$((fails+1)); fi
  if db_exists "$PG_KEYCLOAK_DB"; then log "OK: '$PG_KEYCLOAK_DB' exists"; else log "FAIL: '$PG_KEYCLOAK_DB' missing"; fails=$((fails+1)); fi
  if db_exists "$PG_EDGE_DB"; then log "OK: '$PG_EDGE_DB' exists"; else log "FAIL: '$PG_EDGE_DB' missing"; fails=$((fails+1)); fi

  if db_exists "$PG_PROD_DB"; then
    local leftover_schema
    leftover_schema="$(psql_q "$PG_PROD_DB" "SELECT 1 FROM information_schema.schemata WHERE schema_name='$KC_SCHEMA'" 2>/dev/null || true)"
    if [ "$leftover_schema" != "1" ]; then log "OK: no leftover '$KC_SCHEMA' schema in $PG_PROD_DB"; else log "FAIL: '$KC_SCHEMA' schema still present in $PG_PROD_DB — extraction incomplete"; fails=$((fails+1)); fi
    local partners
    partners="$(psql_q "$PG_PROD_DB" "SELECT count(*) FROM partners" 2>/dev/null || echo ERR)"
    log "$PG_PROD_DB.partners: ${partners:-ERR} rows"
  fi
  if db_exists "$PG_KEYCLOAK_DB"; then
    local realms users creds
    realms="$(psql_q "$PG_KEYCLOAK_DB" "SELECT count(*) FROM public.realm" 2>/dev/null || echo ERR)"
    users="$(psql_q "$PG_KEYCLOAK_DB" "SELECT count(*) FROM public.user_entity" 2>/dev/null || echo ERR)"
    creds="$(psql_q "$PG_KEYCLOAK_DB" "SELECT count(*) FROM public.credential" 2>/dev/null || echo ERR)"
    log "$PG_KEYCLOAK_DB.public.realm: ${realms:-ERR} rows, .user_entity: ${users:-ERR} rows, .credential: ${creds:-ERR} rows"
    { [ "${realms:-0}" != 0 ] 2>/dev/null; } || { log "FAIL: zero realms in $PG_KEYCLOAK_DB — false-pass risk, member logins would be broken"; fails=$((fails+1)); }
    { [ "${creds:-0}" != 0 ] 2>/dev/null; } || { log "FAIL: zero credentials in $PG_KEYCLOAK_DB — members restored but no way to authenticate"; fails=$((fails+1)); }
  fi

  [ "$fails" = 0 ] || die "$fails check(s) failed — see FAIL lines above"
  ok "split verified: $PG_PROD_DB + $PG_KEYCLOAK_DB + $PG_EDGE_DB present, '$PG_OLD_DB' gone, no leftover keycloak schema"
}

# --- dispatch ----------------------------------------------------------------
$DRY_RUN && log "DRY-RUN: no databases created, renamed, or dropped"
case "$PHASE" in
  rename)           do_rename ;;
  extract-keycloak) do_extract_keycloak ;;
  create-edge)      do_create_edge ;;
  verify)           do_verify ;;
  all)              do_rename; do_extract_keycloak; do_create_edge; do_verify ;;
esac

step "Done ($PHASE)"
