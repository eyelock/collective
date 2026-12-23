#!/bin/bash
# initdb-multi-db.sh — create the three per-concern databases on one server
# (ADR-0163 S2 §5): collective_prod, collective_edge, keycloak, all owned by
# the `collective` role.
#
# Mounted at /docker-entrypoint-initdb.d/ so the postgres image's entrypoint
# runs it exactly once, on a FRESH volume only (postgres-data already has a
# PG_VERSION file on every later start — the entrypoint skips initdb.d entirely
# then, same as POSTGRES_DB today). This is the fresh-volume bring-up path.
#
# ┌─ PHASE-D SEAM (restore path — NOT this slice). A restored volume is NOT
# │  fresh: it already carries PG_VERSION, so this initdb.d script NEVER runs
# │  against a restore. On the restore path the databases come from the
# │  pgBackRest restore/transform instead of from here. That restore MUST
# │  land ALL THREE databases — collective_prod, collective_edge, AND keycloak.
# │  pgBackRest backs up the whole cluster, so a physical full/PITR restore
# │  carries all three for free; but any DB-filtered dump/restore or transform
# │  MUST NOT drop `keycloak` (see the ELEVATED keycloak-backup seam in
# │  compose.infra.yml — omitting it is a FALSE-PASS restore where the app
# │  returns but every member is locked out).
# └─
#
# `CREATE DATABASE` has no `IF NOT EXISTS`; the SELECT ... WHERE NOT EXISTS ...
# \gexec idiom is the standard idempotent workaround (harmless if this ever
# runs twice against a volume that already has one of the three).
set -euo pipefail

for db in collective_prod collective_edge keycloak; do
  psql -v ON_ERROR_STOP=1 --username "$POSTGRES_USER" --dbname "$POSTGRES_DB" <<-EOSQL
	SELECT 'CREATE DATABASE $db OWNER $POSTGRES_USER'
	WHERE NOT EXISTS (SELECT FROM pg_database WHERE datname = '$db')\gexec
	EOSQL
done
