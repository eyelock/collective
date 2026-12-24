#!/usr/bin/env bash
# setup-roles.sh — one database role per database, none of them a superuser.
#
#   collective_prod_owner / collective_edge_owner  owns that channel's schema;
#                                                  only migrate logs in as it
#   collective_prod_app   / collective_edge_app    reads and writes rows; the
#                                                  services log in as it
#   keycloak_app                                   owns the keycloak database
#
# Each role can connect to its own database only. The script creates the roles,
# hands existing objects to them and sets the passwords. It is safe to run again,
# and running it changes no service's login: that is DB_ROLES=split
# (fetch-secrets.sh). See docs/runbooks/change/separate-channels.md.
#
# Runs on the box against the infra layer's postgres, as its admin role.
#
#   COLLECTIVE_INFRA_ENV_FILE  file holding the five passwords
#                              (default /etc/collective/infra.env)
#   COLLECTIVE_PG_CONTAINER    (default collective-infra-postgres-1)
#   COLLECTIVE_PG_ADMIN        (default collective)
set -euo pipefail

ENV_FILE="${COLLECTIVE_INFRA_ENV_FILE:-/etc/collective/infra.env}"
CONTAINER="${COLLECTIVE_PG_CONTAINER:-collective-infra-postgres-1}"
ADMIN="${COLLECTIVE_PG_ADMIN:-collective}"

die() { printf 'setup-roles: %s\n' "$*" >&2; exit 1; }
[ -f "$ENV_FILE" ] || die "no env-file at $ENV_FILE"

# password KEY — from the env-file; hex or similar only, since it goes into URLs.
password() {
  local v; v="$(grep -m1 "^$1=" "$ENV_FILE" | cut -d= -f2- || true)"
  [[ "$v" =~ ^[A-Za-z0-9._~-]{16,}$ ]] || die "$1 must be set in $ENV_FILE: 16 or more of A-Z a-z 0-9 . _ ~ - (openssl rand -hex 32)"
  printf '%s' "$v"
}
PROD_PW="$(password PROD_DB_PASSWORD)"
PROD_OWNER_PW="$(password PROD_DB_OWNER_PASSWORD)"
EDGE_PW="$(password EDGE_DB_PASSWORD)"
EDGE_OWNER_PW="$(password EDGE_DB_OWNER_PASSWORD)"
KC_PW="$(password KEYCLOAK_DB_PASSWORD)"

# run DB — SQL on stdin. Passwords travel in it, never on a command line.
run() { docker exec -i "$CONTAINER" psql -q -v ON_ERROR_STOP=1 -U "$ADMIN" -d "$1" -f - >/dev/null; }

# role NAME PASSWORD — create it if absent, then (re)assert its attributes.
role() {
  cat <<SQL
SELECT 'CREATE ROLE $1' WHERE NOT EXISTS (SELECT FROM pg_roles WHERE rolname = '$1')\gexec
ALTER ROLE $1 LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION NOBYPASSRLS PASSWORD '$2';
SQL
}

# hand_over OWNER — give OWNER every schema, relation, type and routine in the
# current database that is not the server's or an extension's.
hand_over() {
  cat <<SQL
CREATE TEMP VIEW app_schemas AS
  SELECT oid, nspname FROM pg_namespace
  WHERE nspname !~ '^pg_' AND nspname <> 'information_schema';
CREATE TEMP VIEW extension_members AS
  SELECT objid FROM pg_depend WHERE deptype = 'e';

SELECT format('ALTER SCHEMA %I OWNER TO $1', nspname) FROM app_schemas\gexec

SELECT format('ALTER %s %I.%I OWNER TO $1',
         CASE c.relkind WHEN 'v' THEN 'VIEW' WHEN 'm' THEN 'MATERIALIZED VIEW'
                        WHEN 'S' THEN 'SEQUENCE' WHEN 'f' THEN 'FOREIGN TABLE' ELSE 'TABLE' END,
         n.nspname, c.relname)
  FROM pg_class c JOIN app_schemas n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p', 'v', 'm', 'S', 'f')
    AND c.oid NOT IN (SELECT objid FROM extension_members)
    -- a sequence belonging to a column follows its table
    AND NOT (c.relkind = 'S' AND EXISTS (SELECT FROM pg_depend d
              WHERE d.objid = c.oid AND d.deptype IN ('a', 'i')))
  ORDER BY c.relkind = 'S'\gexec

SELECT format('ALTER %s %I.%I OWNER TO $1',
         CASE t.typtype WHEN 'd' THEN 'DOMAIN' ELSE 'TYPE' END, n.nspname, t.typname)
  FROM pg_type t JOIN app_schemas n ON n.oid = t.typnamespace
  WHERE (t.typtype IN ('e', 'd', 'r')
         OR (t.typtype = 'c' AND EXISTS (SELECT FROM pg_class c WHERE c.oid = t.typrelid AND c.relkind = 'c')))
    AND t.oid NOT IN (SELECT objid FROM extension_members)\gexec

SELECT format('ALTER ROUTINE %s OWNER TO $1', p.oid::regprocedure)
  FROM pg_proc p JOIN app_schemas n ON n.oid = p.pronamespace
  WHERE p.oid NOT IN (SELECT objid FROM extension_members)\gexec
SQL
}

# own_database DB ROLE... — only these roles (and admins) may connect.
own_database() {
  local db="$1"; shift
  printf 'REVOKE CONNECT ON DATABASE %s FROM PUBLIC;\n' "$db"
  local r; for r in "$@"; do printf 'GRANT CONNECT ON DATABASE %s TO %s;\n' "$db" "$r"; done
}

channel() {
  local db="collective_$1" owner="collective_$1_owner" app="collective_$1_app"
  { role "$owner" "$2"; role "$app" "$3"; } | run postgres
  {
    echo 'BEGIN;'
    # The extensions the migrations use need an admin to create them.
    echo 'CREATE EXTENSION IF NOT EXISTS pgcrypto;'
    echo 'CREATE EXTENSION IF NOT EXISTS vector;'
    echo "ALTER DATABASE $db OWNER TO $owner;"
    hand_over "$owner"
    own_database "$db" "$owner" "$app"
    cat <<SQL
SELECT format('GRANT USAGE ON SCHEMA %I TO $app', nspname) FROM app_schemas\gexec
SELECT format('GRANT SELECT, INSERT, UPDATE, DELETE ON ALL TABLES IN SCHEMA %I TO $app', nspname) FROM app_schemas\gexec
SELECT format('GRANT USAGE, SELECT, UPDATE ON ALL SEQUENCES IN SCHEMA %I TO $app', nspname) FROM app_schemas\gexec
-- What later migrations create, whichever of the two logins runs them.
ALTER DEFAULT PRIVILEGES FOR ROLE $owner, $ADMIN GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO $app;
ALTER DEFAULT PRIVILEGES FOR ROLE $owner, $ADMIN GRANT USAGE, SELECT, UPDATE ON SEQUENCES TO $app;
ALTER DEFAULT PRIVILEGES FOR ROLE $owner, $ADMIN GRANT USAGE ON SCHEMAS TO $app;
SQL
    echo 'COMMIT;'
  } | run "$db"
  printf '  OK   %s: %s, %s\n' "$db" "$owner" "$app"
}

channel prod "$PROD_OWNER_PW" "$PROD_PW"
channel edge "$EDGE_OWNER_PW" "$EDGE_PW"

role keycloak_app "$KC_PW" | run postgres
{
  echo 'BEGIN;'
  echo 'ALTER DATABASE keycloak OWNER TO keycloak_app;'
  hand_over keycloak_app
  own_database keycloak keycloak_app
  echo 'COMMIT;'
} | run keycloak
printf '  OK   keycloak: keycloak_app\n'
