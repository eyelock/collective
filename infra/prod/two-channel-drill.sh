#!/usr/bin/env bash
# two-channel-drill.sh — the ADR-0163 S5 / Phase D1 two-channel dress rehearsal.
#
# Proves the whole three-layer split end to end: restore c1's data into
# collective_prod, extract identity into its own `keycloak` database, seed c0
# fresh into collective_edge, run prod + edge channels on their own tags behind
# real Caddy, and prove a REAL member login on BOTH channels against the
# RESTORED identity (the keycloak-DB false-pass guard). Always tears down.
#
# TWO MODES:
#
#   --local  (or DEPLOY_HOST=local)   LOCAL proof — no AWS, no EC2, no real
#     pgBackRest repo. Runs the entire drill against the `make split` substrate
#     on this machine: it MODELS the physical restore by building a
#     representative OLD-topology `collective` database (app tables + a
#     `keycloak` schema, ADR-0123 shape), then runs the exact same transform,
#     bring-up, reseed, and login-proof logic the real box will. This is how the
#     drill's LOGIC is proven before it is ever pointed at real data — the same
#     discipline the restore transform's own local test uses.
#
#   (default, real box)   Provisions a throwaway EC2 box, restores the REAL
#     pgBackRest repo (read-only), and runs the full drill on real infrastructure,
#     reusing restore-drill.sh's box-lifecycle / SSM / GHCR / teardown scaffolding.
#     Prod-safe by construction: reads prod SSM + the S3 repo READ-ONLY (the box's
#     IAM role is GetObject+ListBucket only, so any archive-push fails and the
#     production backup chain is never written), throwaway box, ALWAYS torn down.
#     The run is gated at the COMMAND LINE (an operator invokes it deliberately,
#     with AWS creds), not inside the script.
#
# Usage:
#   ./two-channel-drill.sh --local                 # the local end-to-end proof
#   ./two-channel-drill.sh --local --keep          # leave the local split up
#   ./two-channel-drill.sh --local --negative      # ALSO prove the false-pass
#                                                  #   guard fires (see below)
#   ./two-channel-drill.sh <prod-tag>              # real box — GATED, refuses
#
# Parameters (env; defaults suit the LOCAL proof — the maintainer overrides for the box):
#   PROD_TAG            prod channel tag (real: SSM DESIRED_VERSION; local: dev)
#   EDGE_TAG           edge channel RC tag (default v0.6.0-rc.1; must exist —
#                       a release step, NOT cut here — brief problem 4)
#   LOGIN_REALM_PROD   realm of the prod-channel login proof (real box: c1)
#   LOGIN_USER_PROD    a REAL member of that realm (real box: NO default — a
#                       real c1 credential must be named; local: a c0 persona,
#                       since the local spike env validates realm c0 on both
#                       channels)
#   LOGIN_PASS_PROD    its password (real box: from SSM; local: dev)
#   LOGIN_REALM_EDGE / LOGIN_USER_EDGE / LOGIN_PASS_EDGE   the edge proof
#                       (c0 / kai / dev — c0 is disposable, defaults are fine)
#   CADDY_REAL_DNS     0 (default) = reach Caddy by HTTP Host header (no real
#                       DNS needed — the runbook's documented fallback); 1 =
#                       prove real Caddy + TLS instead. The box function then
#                       UPSERTs c1.$DRILL_DOMAIN / c0.$DRILL_DOMAIN itself
#                       (Route53, TTL 60) at THIS run's box IP — no manual DNS
#                       step needed, and it's safe to leave stale between runs.
#   DRILL_DOMAIN       hostname base for the CADDY_REAL_DNS=1 proof (default
#                       drill.collectives.eyelock.net). Only read when
#                       CADDY_REAL_DNS=1.
#   FROM_TREE          0 (default) = ship the RELEASE tag's own infra/prod (the
#                       real cutover always uses this — the tag being restored
#                       already carries restore-transform.sh etc). 1 = ship
#                       THIS checkout's infra/prod instead. Needed ONLY while
#                       developing the drill itself against a release tag that
#                       predates it (true today: no released tag yet has
#                       restore-transform.sh) — drop it once a tag does.
set -uo pipefail

HERE="$(cd "$(dirname "$0")" && pwd)"

say()  { printf '\n\033[1m==> %s\033[0m\n' "$*"; }
warn() { printf '\033[1;33m%s\033[0m\n' "$*"; }
# die counts as a failed check, so the closing summary never reports "0 failed".
die()  { FAILS=$((${FAILS:-0}+1)); printf '\n\033[1;31mDRILL FAILED: %s\033[0m\n' "$*" >&2; exit 1; }
# quiet CMD... — run CMD silently; if it fails, print everything it said.
quiet() {
  local out rc
  out="$("$@" 2>&1)" && return 0
  rc=$?
  printf '%s\n' "$out" >&2
  return "$rc"
}

# --- parameters (all overridable; defaults suit the local proof) -------------
MODE=""
KEEP=0
NEGATIVE=0
POS=""
for a in "$@"; do
  case "$a" in
    --local)    MODE=local ;;
    --keep)     KEEP=1 ;;
    --negative) NEGATIVE=1 ;;
    -h|--help)  sed -n '2,44p' "$0" | sed 's/^# \{0,1\}//'; exit 0 ;;
    -*)         die "unknown flag: $a" ;;
    *)          POS="$a" ;;
  esac
done
[ "${DEPLOY_HOST:-}" = local ] && MODE=local

PROD_TAG="${PROD_TAG:-${POS:-dev}}"
EDGE_TAG="${EDGE_TAG:-v0.6.0-rc.1}"
# The demo-user defaults are for the local proof only. On a real box the prod
# login must be a REAL c1 member named explicitly (run_real_box dies without
# one), so LOGIN_USER_PROD gets no default there; the password falls back to
# the SSM lookup below.
if [ "$MODE" = local ]; then
  LOGIN_REALM_PROD="${LOGIN_REALM_PROD:-c0}"
  LOGIN_USER_PROD="${LOGIN_USER_PROD:-noor}"
else
  LOGIN_REALM_PROD="${LOGIN_REALM_PROD:-c1}"
  LOGIN_USER_PROD="${LOGIN_USER_PROD:-}"
fi
LOGIN_PASS_PROD="${LOGIN_PASS_PROD:-dev}"    # real box: from SSM
LOGIN_REALM_EDGE="${LOGIN_REALM_EDGE:-c0}"
LOGIN_USER_EDGE="${LOGIN_USER_EDGE:-kai}"
LOGIN_PASS_EDGE="${LOGIN_PASS_EDGE:-dev}"
CADDY_REAL_DNS="${CADDY_REAL_DNS:-0}"
RECEIPT="${RECEIPT:-$PWD/two-channel-drill-receipt.md}"

# --- real-box parameters (mirror restore-drill.sh; only used in real mode) ----
DUSER="${DEPLOY_USER:-deploy}"
SSH_KEY="${SSH_KEY:-$HOME/.ssh/collective_deploy}"
REGION="${AWS_REGION:-us-east-1}"
SSM_PREFIX="${SSM_PREFIX:-/collective/prod}"
FROM_TREE="${FROM_TREE:-0}"                 # 1 = ship THIS checkout's infra/prod (dev the drill)
# The drill validates on a DRILL hostname (real ACME, no prod DNS touched) —
# c1.$DRILL_DOMAIN -> prod channel, c0.$DRILL_DOMAIN -> edge. With
# CADDY_REAL_DNS=1 the box function UPSERTs these two A-records itself (the box
# IP is only known after provisioning, and it's a fresh IP every run) — no
# manual DNS step needed. Left pointing at a destroyed box between runs is
# harmless (low TTL, next run overwrites it before using it).
DRILL_DOMAIN="${DRILL_DOMAIN:-drill.collectives.eyelock.net}"
DRILL_HOSTED_ZONE_ID="${DRILL_HOSTED_ZONE_ID:-}"  # required for a real-DNS drill (CADDY_REAL_DNS=1)
CADDY_ACME_EMAIL="${CADDY_ACME_EMAIL:-ops@eyelock.net}"
REPO="eyelock/collective"
# CADDY_BASE + PROOF_STYLE are set per mode before the proofs run.
CADDY_BASE="http://localhost"
PROOF_STYLE="local"

# Local topology constants (match env.infra / env.*-channel + the acceptance
# overlays' published host ports).
PG_CONTAINER=collective-infra-postgres-1
PROD_CONCIERGE_PORT=17200
EDGE_CONCIERGE_PORT=18200
PROD_GATEWAY_PORT=17100
EDGE_GATEWAY_PORT=18100
EDGE_REGISTRY_PORT=18101
# Caddy host aliases: c0 -> edge, c1 (and any other host) -> prod (S4 routing).
# These are local-acceptance aliases Caddy is NOT auto-managing TLS for, so they
# reach the :80 catch-all (see up-split-local.sh's note). On the box with
# CADDY_REAL_DNS=1 these become the real per-collective hostnames on :443.
EDGE_HOST_ALIAS="c0.acceptance.local"
PROD_HOST_ALIAS="c1.acceptance.local"

# --- verification bookkeeping ------------------------------------------------
FAILS=0; declare -a ROWS
RECEIPT_WRITTEN=0
# verdict_line RC — the last line of a run. A receipt is named only if this run
# wrote one, so a failed run never points at an earlier run's receipt.
verdict_line() {
  local where="no receipt written"
  [ "$RECEIPT_WRITTEN" = 1 ] && where="receipt: $RECEIPT"
  printf '\n\033[1m════════════════════════════════════════════════\033[0m\n'
  if [ "$FAILS" = 0 ] && [ "$1" = 0 ]; then printf '  \033[1;32m✓ DRILL PASSED\033[0m — %s\n' "$where"
  elif [ "$FAILS" = 0 ]; then printf '  \033[1;31m✗ DRILL FAILED\033[0m — stopped before finishing, exit %s (see above) — %s\n' "$1" "$where"
  else printf '  \033[1;31m✗ DRILL FAILED\033[0m — %s check(s) failed (see above) — %s\n' "$FAILS" "$where"; fi
  printf '\033[1m════════════════════════════════════════════════\033[0m\n'
}
pass() { printf '  \033[32m✓\033[0m %s\n' "$1"; ROWS+=("- [x] $1"); }
fail() { printf '  \033[31m✗ FAIL\033[0m %s\n' "$1"; ROWS+=("- [ ] **FAIL:** $1"); FAILS=$((FAILS+1)); }
note() { printf '    %s\n' "$1"; ROWS+=("  - $1"); }

# One-off psql against a named DB in the infra postgres container.
psql_q() { docker exec -i "$PG_CONTAINER" psql -v ON_ERROR_STOP=1 -U collective -d "$1" -Atc "$2" 2>/dev/null; }

# Local compose invocations (arrays, so --env-file etc. survive word-splitting).
INFRA=(-f "$HERE/compose.infra.yml" -f "$HERE/compose.infra.local-drill.yml" -p collective-infra --env-file "$HERE/env.infra")
PROD=(-f "$HERE/compose.channel.yml" -f "$HERE/compose.channel.acceptance.yml" -p collective-prod --env-file "$HERE/env.prod-channel")
EDGE=(-f "$HERE/compose.channel.yml" -f "$HERE/compose.channel.acceptance.yml" -p collective-edge --env-file "$HERE/env.edge-channel")

wait_healthy() {  # wait_healthy CONTAINER SECONDS
  local c="$1" max="${2:-120}" waited=0 s
  while :; do
    s="$(docker inspect --format '{{.State.Health.Status}}' "$c" 2>/dev/null || echo absent)"
    [ "$s" = healthy ] && return 0
    if [ "$s" = unhealthy ] || [ "$waited" -ge "$max" ]; then
      warn "  $c is '$s' after ${waited}s; its last log lines:" >&2
      docker logs --tail 20 "$c" >&2 || true
      return 1
    fi
    sleep 3; waited=$((waited+3))
  done
}

# extract_access_token — read access_token off a Keycloak token response on stdin.
extract_access_token() {
  python3 -c 'import json,sys
try: print(json.load(sys.stdin).get("access_token",""))
except Exception: print("")'
}

# mint_token REALM USER PASS HOST — mint ALWAYS through Caddy /auth, so the token
# path exercises real Caddy routing. CADDY_REAL_DNS=1 uses https://<host> (real
# ACME); =0 uses CADDY_BASE + a Host header. CADDY_BASE is http://localhost
# locally (compose publishes 80) and http://<box-ip> in real Host-header mode.
mint_token() {
  local realm="$1" user="$2" pass="$3" host="$4" curlargs=()
  if [ "$CADDY_REAL_DNS" = 1 ]; then
    curlargs=(-s "https://$host/auth/realms/$realm/protocol/openid-connect/token")
  else
    curlargs=(-s -H "Host: $host" "$CADDY_BASE/auth/realms/$realm/protocol/openid-connect/token")
  fi
  curl "${curlargs[@]}" -H 'Content-Type: application/x-www-form-urlencoded' \
    -d "grant_type=password&client_id=collective-platform&username=$user&password=$pass" \
    | extract_access_token
}

# caddy_get PATH HOST — authenticated-agnostic GET through Caddy (real DNS or
# Host header). Extra curl args (e.g. -H Authorization) pass through as $3+.
caddy_get_code() {
  local path="$1" host="$2"; shift 2
  if [ "$CADDY_REAL_DNS" = 1 ]; then
    curl -s -o /dev/null -w '%{http_code}' "$@" "https://$host$path"
  else
    curl -s -o /dev/null -w '%{http_code}' "$@" -H "Host: $host" "$CADDY_BASE$path"
  fi
}

# ============================================================================
# LOCAL MODE — the end-to-end proof against the `make split` substrate.
# ============================================================================
teardown_local() {
  local rc=$?
  if [ "$KEEP" = 1 ]; then
    warn "--keep: local split LEFT UP (down with: infra/prod/down-split-local.sh -v)"
  else
    say "teardown — dropping the local split (containers + volumes + network)"
    docker rm -f d1-kc-import >/dev/null 2>&1 || true
    COLLECTIVE_SIGNING_KEY_PEM=down-noop "$HERE/down-split-local.sh" -v >/dev/null 2>&1 || true
    echo "  local split down"
  fi
  verdict_line "$rc"
  { [ "$FAILS" = 0 ] && [ "$rc" = 0 ]; } && exit 0 || exit 1
}

run_local() {
  trap teardown_local EXIT

  say "Phase D1 two-channel dress rehearsal — LOCAL mode (no AWS, no real repo)"
  note "prod tag=$PROD_TAG   edge tag=$EDGE_TAG   Caddy=$([ "$CADDY_REAL_DNS" = 1 ] && echo 'real DNS/TLS' || echo 'HTTP Host-header (local)')"

  # --- 0/9 preflight ---
  say "0/9  preflight (images, signing key, tools)"
  command -v docker >/dev/null || die "docker not on PATH"
  command -v curl >/dev/null || die "curl not on PATH"
  command -v python3 >/dev/null || die "python3 not on PATH"
  local img
  for img in gateway registry migrate postgres web concierge collective-mcp meter notifier logger; do
    docker image inspect "collective-$img:dev" >/dev/null 2>&1 || die "missing image collective-$img:dev — run 'make images' first"
  done
  pass "all collective-*:dev images present"
  local PEM="$HERE/../dev/collective-signing.pem"
  if [ ! -f "$PEM" ]; then
    mkdir -p "$HERE/../dev"
    openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out "$PEM" 2>/dev/null || die "signing key gen failed"
  fi
  export COLLECTIVE_SIGNING_KEY_PEM; COLLECTIVE_SIGNING_KEY_PEM="$(cat "$PEM")"
  pass "dev signing key present"

  # --- 1/9 secrets (local: dev values, no SSM) ---
  say "1/9  secrets — LOCAL dev values (a real box reads these from SSM)"
  note "POSTGRES_PASSWORD=dev, KEYCLOAK_ADMIN=admin — from env.infra / env.*-channel"

  # --- 2/9 clean slate + shared network ---
  say "2/9  clean any prior split + ensure the shared network"
  docker rm -f d1-kc-import >/dev/null 2>&1 || true
  COLLECTIVE_SIGNING_KEY_PEM=down-noop "$HERE/down-split-local.sh" -v >/dev/null 2>&1 || true
  "$HERE/ensure-shared-network.sh"

  # --- 3/9 infra postgres only (models the box before the restore lands) ---
  say "3/9  bring up infra Postgres only (empty; models the box pre-restore)"
  quiet docker compose "${INFRA[@]}" up -d postgres || die "infra postgres up failed"
  wait_healthy "$PG_CONTAINER" 90 || die "infra postgres did not become healthy"
  pass "infra postgres healthy"

  # --- 4/9 MODEL the restore: build the old-topology `collective` database ---
  # On the box this step IS restore.sh against the real pgBackRest repo, which
  # brings back one `collective` DB (app tables + `keycloak` schema, ADR-0123).
  # Locally we build that representative shape directly — the same substitution
  # the transform's own local test uses. No real repo is touched.
  say "4/9  MODEL the physical restore — build old-topology 'collective' (app + keycloak schema)"
  psql_q postgres "DROP DATABASE IF EXISTS collective_prod" >/dev/null
  psql_q postgres "DROP DATABASE IF EXISTS collective_edge" >/dev/null
  psql_q postgres "DROP DATABASE IF EXISTS keycloak"        >/dev/null
  psql_q postgres "CREATE DATABASE collective OWNER collective" >/dev/null
  quiet docker run --rm --network collective-shared \
    -e DATABASE_URL="postgres://collective:dev@postgres:5432/collective?sslmode=disable" \
    "collective-migrate:$PROD_TAG" up || die "app migrate against collective failed"
  psql_q collective "CREATE SCHEMA IF NOT EXISTS keycloak AUTHORIZATION collective" >/dev/null
  # Throwaway Keycloak imports the dev realms INTO the keycloak schema — exactly
  # the ADR-0123 pre-split placement. It is stopped before the drill proper, so
  # nothing downstream depends on this import — the realms now live in the DB.
  docker rm -f d1-kc-import >/dev/null 2>&1 || true
  quiet docker run -d --name d1-kc-import --network collective-shared \
    -e KEYCLOAK_ADMIN=admin -e KEYCLOAK_ADMIN_PASSWORD=admin \
    -e KC_DB=postgres -e KC_DB_URL=jdbc:postgresql://postgres:5432/collective \
    -e KC_DB_USERNAME=collective -e KC_DB_PASSWORD=dev -e KC_DB_SCHEMA=keycloak \
    -v "$HERE/../keycloak":/opt/keycloak/data/import:ro \
    quay.io/keycloak/keycloak:24.0 start-dev --import-realm \
    || die "throwaway keycloak importer failed to start"
  local w=0
  while :; do
    docker logs d1-kc-import 2>&1 | grep -q "Running the server in development mode" && break
    docker logs d1-kc-import 2>&1 | grep -qi "Failed to start" && { docker logs --tail 8 d1-kc-import >&2; docker rm -f d1-kc-import >/dev/null 2>&1; die "keycloak import failed"; }
    [ "$w" -ge 90 ] && { docker rm -f d1-kc-import >/dev/null 2>&1; die "keycloak import timed out"; }
    sleep 3; w=$((w+3))
  done
  docker rm -f d1-kc-import >/dev/null 2>&1 || true
  local pre_realms pre_creds
  pre_realms="$(psql_q collective "SELECT count(*) FROM keycloak.realm")"
  pre_creds="$(psql_q collective "SELECT count(*) FROM keycloak.credential")"
  if [ "${pre_realms:-0}" -gt 0 ] && [ "${pre_creds:-0}" -gt 0 ]; then
    pass "modeled restore: 'collective' has app tables + keycloak schema ($pre_realms realms, $pre_creds creds)"
  else
    die "modeled restore did not populate the keycloak schema"
  fi

  # --- 5/9 THE TRANSFORM (identity-safety crux) ---
  say "5/9  restore-transform.sh — collective -> collective_prod + own keycloak DB + fresh edge"
  if COLLECTIVE_POSTGRES_CONTAINER="$PG_CONTAINER" "$HERE/restore-transform.sh" all; then
    pass "transform ran + verified (rename, keycloak extraction, fresh edge)"
  else
    die "restore-transform.sh failed — see output above (identity-safety crux)"
  fi

  # --- 6/9 infra Keycloak (NO import) + Caddy against the restored keycloak DB ---
  say "6/9  bring up infra Keycloak (NO realm import) + Caddy against the RESTORED keycloak DB"
  note "no --import-realm: realms MUST come back from the restore, or a lost keycloak DB is a visible login failure (the false-pass guard)"
  quiet docker compose "${INFRA[@]}" up -d keycloak caddy || die "infra keycloak/caddy up failed"
  wait_healthy collective-infra-keycloak-1 120 || die "infra keycloak did not become healthy against the restored DB"
  pass "infra keycloak healthy — serving the RESTORED keycloak DB, no import"

  # --- channel-awareness guards (S3) — proven here, no images needed ---
  say "     deploy.sh channel guards (ADR-0163 S3)"
  if COLLECTIVE_ENV_FILE=/tmp/d1-prod.env COLLECTIVE_PROD_DIR="$HERE" "$HERE/deploy.sh" --channel prod "$EDGE_TAG" >/dev/null 2>&1; then
    fail "deploy.sh let a pre-release tag ($EDGE_TAG) onto the PROD channel"
  else
    pass "deploy.sh rejects pre-release tag on prod ($EDGE_TAG) — edge-only (S3 guard)"
  fi

  # --- 7/9 both channels on their own tags ---
  # LOCAL bring-up is via the acceptance compose (built :dev images, published
  # ports) — the proven `make split` path. On the box this step IS
  # `deploy.sh --channel prod $PROD_TAG` + `--channel edge $EDGE_TAG` (pull +
  # migrate + health poll); its channel-isolation guards are proven just above.
  say "7/9  bring up prod channel ($PROD_TAG) + edge channel ($EDGE_TAG)"
  quiet docker compose "${EDGE[@]}" up -d || die "edge channel up failed"
  quiet docker compose "${PROD[@]}" up -d || die "prod channel up failed"
  wait_healthy collective-prod-gateway-1 180 || die "prod gateway did not become healthy"
  wait_healthy collective-edge-gateway-1 180 || die "edge gateway did not become healthy"
  pass "prod channel healthy (collective_prod — restored data, migrate fast-forwarded)"
  pass "edge channel healthy (collective_edge — fresh, migrate baseline)"

  # --- 8/9 reseed c0 into edge (the reconciliation decision, problem 3) ---
  # Decision (checkpoint-approved): c0 is reseeded FRESH into edge, NOT
  # reconciled from restored rows. collective_edge came up EMPTY from the
  # transform; edge's own migrate baseline-seeded c0 fresh. Prove edge is a
  # live, writable, fresh c0 with the RESTORED identity — and isolated from
  # prod — by a real authenticated write that lands in edge only.
  # (The full lived-in scenario is seed.sh/demo-seed on the box; the local proof
  #  is one real authenticated write, proportionate to the local vehicle.)
  say "8/9  reseed c0 into edge — fresh, isolated from prod (problem 3)"
  local edge_c0
  edge_c0="$(psql_q collective_edge "SELECT count(*) FROM collectives WHERE slug='c0'")"
  if [ "${edge_c0:-0}" -gt 0 ]; then pass "collective_edge has c0 fresh from edge's own migrate (not the restore)"; else fail "collective_edge missing c0"; fi
  local ktok marker="D1 drill reseed marker $$"
  ktok="$(mint_token c0 "$LOGIN_USER_EDGE" "$LOGIN_PASS_EDGE" "$EDGE_HOST_ALIAS")"
  if [ -z "$ktok" ]; then
    fail "could not mint $LOGIN_USER_EDGE token for the reseed write"
  else
    local code in_edge in_prod
    code="$(curl -s -o /dev/null -w '%{http_code}' -X POST "http://localhost:$EDGE_REGISTRY_PORT/v1/workspaces/$LOGIN_USER_EDGE/cards" \
      -H "Authorization: Bearer $ktok" -H 'Content-Type: application/json' \
      -d "{\"name\":\"$marker\",\"skills\":[\"drill\"],\"availability\":\"available\"}" 2>/dev/null || true)"
    in_edge="$(psql_q collective_edge "SELECT count(*) FROM contractor_cards WHERE name='$marker'")"
    in_prod="$(psql_q collective_prod "SELECT count(*) FROM contractor_cards WHERE name='$marker'")"
    if { [ "$code" = 200 ] || [ "$code" = 201 ]; } && [ "${in_edge:-0}" -gt 0 ]; then
      pass "fresh authenticated write on edge as $LOGIN_USER_EDGE (HTTP $code) landed in collective_edge"
    else
      fail "reseed write failed (HTTP $code, in_edge=${in_edge:-0})"
    fi
    if [ "${in_prod:-0}" = 0 ]; then pass "reseed write ABSENT from collective_prod (channel data isolation)"; else fail "reseed write leaked into collective_prod"; fi
  fi

  # --- 9/9 VERIFY — mandatory keycloak-DB proof + both channel logins ---
  say "9/9  verify — the MANDATORY keycloak-DB false-pass guard + both channel logins"
  verify_and_login_proofs

  # --- optional negative self-test: prove the guard actually fails a false pass -
  [ "$NEGATIVE" = 1 ] && negative_self_test

  write_receipt local
}

# verify_and_login_proofs — the false-pass guard. Runs in local mode; the real
# box path calls the identical logic (only the token host + concierge address
# differ, both parameterized). NOTHING here is skippable — a missing credential
# is a FAILURE, not a skip (the explicit contrast with restore-drill.sh).
verify_and_login_proofs() {
  # (a) DB-level guard: the restored keycloak DB must hold the realms AND
  #     credentials BEFORE any token is attempted. A restore that silently lost
  #     keycloak fails HERE, loud.
  local realms
  realms="$(psql_q keycloak "SELECT string_agg(name,',' ORDER BY name) FROM public.realm")"
  note "restored keycloak DB realms: ${realms:-<none>}"
  case ",${realms}," in *",$LOGIN_REALM_PROD,"*) pass "restored keycloak DB carries realm '$LOGIN_REALM_PROD' (prod)";; *) fail "realm '$LOGIN_REALM_PROD' missing from restored keycloak DB";; esac
  case ",${realms}," in *",$LOGIN_REALM_EDGE,"*) pass "restored keycloak DB carries realm '$LOGIN_REALM_EDGE' (edge)";; *) fail "realm '$LOGIN_REALM_EDGE' missing from restored keycloak DB";; esac
  local creds
  creds="$(psql_q keycloak "SELECT count(*) FROM public.credential")"
  if [ "${creds:-0}" -gt 0 ]; then pass "restored keycloak DB has $creds credential(s) — members can authenticate"; else fail "ZERO credentials in restored keycloak DB — false-pass (app up, everyone locked out)"; fi

  # (b) prod-channel login proof: token (through Caddy) + end-to-end validation.
  proof_channel "PROD" "$LOGIN_REALM_PROD" "$LOGIN_USER_PROD" "$LOGIN_PASS_PROD" "$PROD_HOST_ALIAS" "$PROD_CONCIERGE_PORT" "$PROD_GATEWAY_PORT"
  # (c) edge-channel login proof.
  proof_channel "EDGE" "$LOGIN_REALM_EDGE" "$LOGIN_USER_EDGE" "$LOGIN_PASS_EDGE" "$EDGE_HOST_ALIAS" "$EDGE_CONCIERGE_PORT" "$EDGE_GATEWAY_PORT"
}

# proof_channel LABEL REALM USER PASS HOST CONCIERGE_PORT GATEWAY_PORT
# LOCAL style: the authenticated end-to-end call hits the channel's concierge on
# its published port (as restore-drill.sh does). BOX style: the whole proof goes
# through real Caddy — token via /auth, then an authenticated gateway GET
# (/v1/inbox) that Caddy routes to THIS channel's gateway by host, so a 200
# proves routing + JWKS-validation of the restored identity end to end.
proof_channel() {
  local label="$1" realm="$2" user="$3" pass="$4" host="$5" cport="$6" gport="$7"
  [ -n "$user" ] || { fail "$label login proof: no LOGIN_USER set — a real member MUST be named (not skippable)"; return; }
  local tok
  tok="$(mint_token "$realm" "$user" "$pass" "$host")"
  if [ -z "$tok" ]; then fail "$label login proof: token mint FAILED for $user@$realm through Caddy — restored identity not authenticating"; return; fi
  pass "$label login: $user@$realm minted a token through real Caddy (restored keycloak DB)"
  if [ "$PROOF_STYLE" = box ]; then
    # JWKS through Caddy (the channel's gateway serves it at /v1/.well-known/…).
    local jwks; jwks="$(caddy_get_code /v1/.well-known/jwks.json "$host" || true)"
    if [ "$jwks" = 200 ]; then pass "$label gateway JWKS reachable through Caddy (200)"; else fail "$label gateway JWKS returned $jwks"; fi
    # Authenticated gateway GET through Caddy — routes to THIS channel by host.
    local ic; ic="$(caddy_get_code /v1/inbox "$host" -H "Authorization: Bearer $tok" || true)"
    if [ "$ic" = 200 ]; then pass "$label restored token validates end-to-end through Caddy (/v1/inbox 200)"; else fail "$label /v1/inbox through Caddy returned $ic"; fi
  else
    # gateway JWKS reachable (the restored realm's keys serve).
    local jwks; jwks="$(curl -s -o /dev/null -w '%{http_code}' "http://localhost:$gport/v1/.well-known/jwks.json" || true)"
    if [ "$jwks" = 200 ]; then pass "$label gateway JWKS reachable (200)"; else fail "$label gateway JWKS returned $jwks"; fi
    # end-to-end: the token validates against the channel's stack (concierge ->
    # registry, JWKS from the restored keycloak). /v1/concierge/discover is a concierge
    # endpoint (reached on its port, as restore-drill.sh does).
    local dc; dc="$(curl -s -o /dev/null -w '%{http_code}' -H "Authorization: Bearer $tok" "http://localhost:$cport/v1/concierge/discover" || true)"
    if [ "$dc" = 200 ]; then pass "$label restored token validates end-to-end (/v1/concierge/discover 200)"; else fail "$label /v1/concierge/discover returned $dc"; fi
  fi
}

# negative_self_test — prove the false-pass guard is not a rubber stamp: wipe the
# edge login user's credentials from the restored keycloak DB, restart Keycloak,
# and assert the login proof now FAILS. Restores nothing (the box is torn down).
negative_self_test() {
  say "NEGATIVE self-test — wipe a credential, prove the login proof FAILS"
  psql_q keycloak "DELETE FROM public.credential WHERE user_id IN (SELECT id FROM public.user_entity WHERE username='$LOGIN_USER_EDGE')" >/dev/null || true
  # A Keycloak that did not come back would also refuse the token and read as a
  # pass, so a failed restart stops the drill.
  quiet docker compose "${INFRA[@]}" restart keycloak || die "infra keycloak restart failed"
  wait_healthy collective-infra-keycloak-1 120 || die "infra keycloak did not become healthy after the restart"
  local tok; tok="$(mint_token "$LOGIN_REALM_EDGE" "$LOGIN_USER_EDGE" "$LOGIN_PASS_EDGE" "$EDGE_HOST_ALIAS")"
  if [ -z "$tok" ]; then pass "NEGATIVE: with the credential wiped, $LOGIN_USER_EDGE can NO LONGER log in — the guard would catch a false-pass restore"
  else fail "NEGATIVE: token STILL minted after wiping the credential — the guard is not effective"; fi
}

write_receipt() {
  say "receipt -> $RECEIPT"
  local verdict; verdict=$([ "$FAILS" = 0 ] && echo "GREEN — local D1 proof" || echo "RED — $FAILS check(s) failed")
  {
    echo "## Two-channel dress-rehearsal receipt ($1 mode) — $verdict"
    echo
    echo "- prod tag: $PROD_TAG   ·   edge tag: $EDGE_TAG"
    echo "- prod login: $LOGIN_USER_PROD@$LOGIN_REALM_PROD   ·   edge login: $LOGIN_USER_EDGE@$LOGIN_REALM_EDGE"
    echo "- Caddy: $([ "$CADDY_REAL_DNS" = 1 ] && echo 'real DNS/TLS' || echo 'HTTP Host-header (local)')"
    echo
    echo "### Checks"
    printf '%s\n' "${ROWS[@]}"
  } > "$RECEIPT" && RECEIPT_WRITTEN=1 && echo "  written"
}

# ============================================================================
# REAL-BOX MODE — a THROWAWAY box, the REAL pgBackRest repo (read-only), always
# torn down. Evolves restore-drill.sh's proven box lifecycle to the three-project
# split. It only ever READS prod (SSM boot-secrets + the S3 repo, exactly as
# restore-drill.sh does) and never writes prod: the drill box's IAM role is
# read-only on the repo (drill.sh applies enable_archive_read=true — GetObject +
# ListBucket only), so any archive-push the restored cluster attempts FAILS and
# the production backup chain is untouched. Validates on a DRILL hostname with
# real ACME; the EIP flip for the cutover is D2 (NOT here).
# ============================================================================
HOST="${DEPLOY_HOST:-}"
DRILL_SH="$HERE/../terraform/drill.sh"
TF_DIR="$HERE/../terraform/providers/aws"
EXTERNAL_HOST=0; [ -n "$HOST" ] && [ "$HOST" != local ] && EXTERNAL_HOST=1
PROVISIONED=0

ssm()  { aws ssm get-parameter --region "$REGION" --name "$SSM_PREFIX/$1" --with-decryption --query Parameter.Value --output text; }
# Retry transient connect failures (a bare TCP timeout/refused — NOT an auth or
# remote-command failure) up to 3 tries with backoff. A single flaky network
# blip otherwise tears down the whole box and loses a 15+ minute restore.
_ssh_retry() {
  local tries=0 rc
  while :; do
    "$@"; rc=$?
    [ $rc -eq 0 ] && return 0
    tries=$((tries+1))
    [ $tries -ge 3 ] && return $rc
    warn "  transient connect failure (rc=$rc), retry $tries/3 in 5s..."
    sleep 5
  done
}
sshb() { _ssh_retry ssh -i "$SSH_KEY" -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 "$DUSER@$HOST" "$@"; }
scpb() { _ssh_retry scp -i "$SSH_KEY" -o StrictHostKeyChecking=accept-new -o ConnectTimeout=10 "$@"; }
# rbox — run a command ON the box as root with the throwaway signing PEM exported
# (root-600, so it must be cat'd under sudo). The command in $1 must not contain
# single quotes (same constraint as restore-drill.sh's rbox).
rbox() { sshb "sudo bash -c 'cd /opt/collective; export COLLECTIVE_SIGNING_KEY_PEM=\"\$(cat /etc/collective/collective-signing.pem)\"; $1'"; }

teardown_box() {
  local rc=$?
  if [ "$EXTERNAL_HOST" = 1 ] || [ "$PROVISIONED" != 1 ]; then :
  elif [ "$KEEP" = 1 ]; then
    warn "--keep: box $HOST LEFT UP and BILLING. Destroy it with: $DRILL_SH aws --destroy-only"
  else
    say "teardown — destroying the drill box"
    if AWS_DEFAULT_REGION="$REGION" "$DRILL_SH" aws --destroy-only >/tmp/d1-teardown.log 2>&1; then echo "  box destroyed"
    else warn "  TEARDOWN FAILED — destroy by hand NOW: $DRILL_SH aws --destroy-only (log: /tmp/d1-teardown.log)"; fi
  fi
  verdict_line "$rc"
  { [ "$FAILS" = 0 ] && [ "$rc" = 0 ]; } && exit 0 || exit 1
}

run_real_box() {
  command -v aws >/dev/null || die "aws CLI required for real-box mode"
  trap teardown_box EXIT
  PROOF_STYLE=box

  # PROD_TAG: the currently-deployed release (SSM DESIRED_VERSION) unless given.
  [ "$PROD_TAG" = dev ] && PROD_TAG="$(ssm DESIRED_VERSION)"
  [ -n "$PROD_TAG" ] || die "no PROD_TAG and DESIRED_VERSION unreadable"

  say "Phase D1 two-channel dress rehearsal — REAL box (prod=$PROD_TAG, edge=$EDGE_TAG)"
  note "reads prod SSM + repo READ-ONLY; drill hostname $DRILL_DOMAIN; ACME=$([ "$CADDY_REAL_DNS" = 1 ] && echo on || echo 'off (Host-header)')"
  [ -n "$LOGIN_USER_PROD" ] || die "LOGIN_USER_PROD must name a REAL c1 member for the prod login proof (and LOGIN_REALM_PROD=c1)"

  # --- 0/9 provision a throwaway box --------------------------------------
  if [ "$EXTERNAL_HOST" = 1 ]; then
    say "0/9  using existing box $HOST (will NOT tear it down)"
  else
    say "0/9  provision a throwaway drill box"
    AWS_DEFAULT_REGION="$REGION" DRILL_INSTANCE="${DRILL_INSTANCE:-t3a.large}" "$DRILL_SH" aws --keep || die "provisioning failed"
    PROVISIONED=1
    HOST="$(cd "$TF_DIR" && tofu output -raw public_ip 2>/dev/null)" || die "could not read box IP"
    [ -n "$HOST" ] || die "box IP empty"
    pass "box up at $HOST"
  fi
  CADDY_BASE="http://$HOST"   # Host-header proofs target the box's public IP

  if [ "$CADDY_REAL_DNS" = 1 ]; then
    say "0/9  point c1.$DRILL_DOMAIN / c0.$DRILL_DOMAIN at $HOST (drill DNS, TTL 60)"
    aws route53 change-resource-record-sets --hosted-zone-id "$DRILL_HOSTED_ZONE_ID" --change-batch "{
      \"Comment\":\"two-channel-drill: point at this run's throwaway box\",
      \"Changes\":[
        {\"Action\":\"UPSERT\",\"ResourceRecordSet\":{\"Name\":\"c1.$DRILL_DOMAIN.\",\"Type\":\"A\",\"TTL\":60,\"ResourceRecords\":[{\"Value\":\"$HOST\"}]}},
        {\"Action\":\"UPSERT\",\"ResourceRecordSet\":{\"Name\":\"c0.$DRILL_DOMAIN.\",\"Type\":\"A\",\"TTL\":60,\"ResourceRecords\":[{\"Value\":\"$HOST\"}]}}
      ]}" >/dev/null || die "route53 UPSERT for drill DNS failed"
    note "waiting 30s for DNS to propagate before Caddy requests ACME certs..."
    sleep 30
    pass "drill DNS points at $HOST"
  fi

  # --- 1/9 secrets from SSM (read-only) -----------------------------------
  say "1/9  fetch boot + backup secrets from SSM (read-only)"
  local CIPHER BUCKET ROOTKEY PGPASS KCPASS GHCR PROVSEC
  CIPHER=$(ssm PGBACKREST_REPO1_CIPHER_PASS) || die "cannot read cipher pass"
  BUCKET=$(ssm PGBACKREST_REPO1_S3_BUCKET)   || die "cannot read bucket"
  ROOTKEY=$(ssm COLLECTIVE_ROOT_KEY)         || die "cannot read root key"
  PGPASS=$(ssm POSTGRES_PASSWORD)            || die "cannot read postgres password"
  KCPASS=$(ssm KEYCLOAK_ADMIN_PASSWORD)      || die "cannot read keycloak admin password"
  GHCR=$(ssm GHCR_TOKEN 2>/dev/null || true)
  PROVSEC=$(ssm COLLECTIVE_PROVISIONER_SECRET 2>/dev/null || true)
  [ -n "$PROVSEC" ] || PROVSEC=$(openssl rand -hex 24)
  # Login-proof passwords: from SSM (DEMO_<USER>_PASSWORD) unless supplied.
  [ "$LOGIN_PASS_PROD" = dev ] && LOGIN_PASS_PROD=$(ssm "DEMO_$(printf '%s' "$LOGIN_USER_PROD" | tr '[:lower:]' '[:upper:]')_PASSWORD" 2>/dev/null || echo dev)
  [ "$LOGIN_PASS_EDGE" = dev ] && LOGIN_PASS_EDGE=$(ssm "DEMO_$(printf '%s' "$LOGIN_USER_EDGE" | tr '[:lower:]' '[:upper:]')_PASSWORD" 2>/dev/null || echo dev)
  # seed.sh (step 8, edge only) needs ALL demo users' passwords in edge.env, not
  # just the one this run logs in as — it seeds kai/sam/noor/priya/marcus/jo.
  local DEMO_KAI_PASSWORD DEMO_SAM_PASSWORD DEMO_NOOR_PASSWORD DEMO_PRIYA_PASSWORD DEMO_MARCUS_PASSWORD DEMO_JO_PASSWORD
  DEMO_KAI_PASSWORD=$(ssm DEMO_KAI_PASSWORD)       || die "cannot read DEMO_KAI_PASSWORD"
  DEMO_SAM_PASSWORD=$(ssm DEMO_SAM_PASSWORD)       || die "cannot read DEMO_SAM_PASSWORD"
  DEMO_NOOR_PASSWORD=$(ssm DEMO_NOOR_PASSWORD)     || die "cannot read DEMO_NOOR_PASSWORD"
  DEMO_PRIYA_PASSWORD=$(ssm DEMO_PRIYA_PASSWORD)   || die "cannot read DEMO_PRIYA_PASSWORD"
  DEMO_MARCUS_PASSWORD=$(ssm DEMO_MARCUS_PASSWORD) || die "cannot read DEMO_MARCUS_PASSWORD"
  DEMO_JO_PASSWORD=$(ssm DEMO_JO_PASSWORD)         || die "cannot read DEMO_JO_PASSWORD"
  pass "secrets fetched (bucket=$BUCKET, cipher=${CIPHER:0:6}…)"

  # --- 2/9 stage components (the RELEASE's own, unless FROM_TREE=1) --------
  say "2/9  stage split components -> $HOST:/opt/collective"
  local SRC W=""
  if [ "$FROM_TREE" = 1 ]; then
    warn "  FROM_TREE=1: shipping THIS checkout's infra/prod (developing the drill)"
    SRC="$HERE"
  else
    local TOKEN; TOKEN=$(ssm GITHUB_DEPLOY_TOKEN) || die "cannot read GITHUB_DEPLOY_TOKEN"
    W=$(mktemp -d)
    curl -fsSL -H "Authorization: Bearer $TOKEN" -H "Accept: application/vnd.github.v3.tarball" \
      "https://api.github.com/repos/$REPO/tarball/$PROD_TAG" -o "$W/rel.tgz" || die "release tarball fetch failed for $PROD_TAG"
    mkdir -p "$W/x"; tar -xzf "$W/rel.tgz" -C "$W/x"
    SRC="$W/x/$(ls "$W/x")/infra/prod"
    [ -f "$SRC/restore-transform.sh" ] || die "release $PROD_TAG has no restore-transform.sh — the split isn't in that tag; use a tag that has D1, or FROM_TREE=1"
  fi
  sshb "sudo mkdir -p /opt/collective/postgres /opt/collective/caddy && sudo chown -R $DUSER:$DUSER /opt/collective" || die "cannot prep /opt/collective"
  scpb "$SRC/compose.infra.yml" "$SRC/compose.infra.box.yml" "$SRC/compose.channel.yml" \
       "$SRC/deploy.sh" "$SRC/restore.sh" "$SRC/restore-transform.sh" "$SRC/render-config.sh" \
       "$SRC/ensure-shared-network.sh" "$SRC/seed.sh" "$SRC/pg-saturation-sensor.sh" \
       "$DUSER@$HOST:/opt/collective/" || die "scp components failed"
  scpb "$SRC/postgres/initdb-multi-db.sh" "$SRC/postgres/pgbackrest.conf" "$SRC/postgres/Dockerfile" \
       "$DUSER@$HOST:/opt/collective/postgres/" || die "scp postgres/ failed"
  scpb -r "$SRC/caddy/." "$DUSER@$HOST:/opt/collective/caddy/" || die "scp caddy/ failed"
  # Real ACME on the DRILL hostname: generate a drill Caddyfile that serves
  # c0/c1.$DRILL_DOMAIN (importing the unchanged route files) so ACME issues for
  # the drill names — the committed Caddyfile only knows the prod hostnames.
  if [ "$CADDY_REAL_DNS" = 1 ]; then
    local CF; CF=$(mktemp)
    {
      printf '{\n\temail %s\n}\n\n' "$CADDY_ACME_EMAIL"
      printf 'c1.%s {\n\timport c1-routes.conf\n\tencode gzip\n}\n\n' "$DRILL_DOMAIN"
      printf 'c0.%s {\n\timport c0-routes.conf\n\tencode gzip\n}\n\n' "$DRILL_DOMAIN"
      # Caddyfile blocks require '{' to be the LAST token on its line — a
      # same-line body ("handle @c0 { import ... }") is a parse error ("Unexpected
      # next token after '{' on same line"), which crash-looped caddy here.
      printf ':80 {\n\t@c0 host c0.%s\n\thandle @c0 {\n\t\timport c0-routes.conf\n\t}\n\thandle {\n\t\timport c1-routes.conf\n\t}\n}\n' "$DRILL_DOMAIN"
    } >"$CF"
    scpb "$CF" "$DUSER@$HOST:/opt/collective/caddy/Caddyfile" || die "scp drill Caddyfile failed"
    rm -f "$CF"
  fi
  sshb 'chmod +x /opt/collective/*.sh' || true
  [ -n "$W" ] && rm -rf "$W"
  pass "components staged (incl restore-transform.sh + pg-saturation-sensor.sh)"

  # GHCR login (release images are private; the box role can't read SSM).
  # Base64 in the command string, not piped stdin — sshb retries transient
  # connect failures, and a retry re-runs the whole remote command but can't
  # replay an already-consumed stdin pipe, so a piped secret here would fail
  # every retry regardless of whether the token itself is good.
  if [ -n "$GHCR" ]; then
    if sshb "echo $(printf '%s' "$GHCR" | base64) | base64 -d | sudo docker login ghcr.io -u x-access-token --password-stdin" >/dev/null 2>&1; then
      pass "authenticated to ghcr.io"
    else
      die "docker login ghcr.io failed (bad GHCR_TOKEN?)"
    fi
  else
    warn "  no GHCR_TOKEN in SSM — private image pulls will fail"
  fi

  # --- 3/9 assemble env-files + signing key + shared network --------------
  say "3/9  assemble /etc/collective/{infra,prod,edge}.env + signing.pem"
  sshb 'sudo mkdir -p /etc/collective && sudo openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 -out /etc/collective/collective-signing.pem 2>/dev/null && sudo chmod 600 /etc/collective/collective-signing.pem' || die "signing key gen failed"
  # infra.env — read directly by compose.infra.yml (+ drill overlay) and restore.sh.
  # PGBACKREST_* static keys + the two SSM secrets (bucket, cipher); IAM instance
  # role supplies S3 creds (KEY_TYPE=auto), read-only, so the drill never writes prod.
  local infra_env; infra_env=$(cat <<EOF
POSTGRES_PASSWORD=$PGPASS
KEYCLOAK_ADMIN=admin
KEYCLOAK_ADMIN_PASSWORD=$KCPASS
CADDY_ACME_EMAIL=$CADDY_ACME_EMAIL
CADDY_SITE_ADDRESS=$([ "$CADDY_REAL_DNS" = 1 ] && echo "c1.$DRILL_DOMAIN, c0.$DRILL_DOMAIN" || echo ":80")
INFRA_ENV_FILE=/etc/collective/infra.env
PGBACKREST_REPO1_TYPE=s3
PGBACKREST_REPO1_S3_BUCKET=$BUCKET
PGBACKREST_REPO1_S3_REGION=$REGION
PGBACKREST_REPO1_S3_ENDPOINT=s3.$REGION.amazonaws.com
PGBACKREST_REPO1_S3_KEY_TYPE=auto
PGBACKREST_REPO1_PATH=/pgbackrest
PGBACKREST_REPO1_CIPHER_TYPE=aes-256-cbc
PGBACKREST_REPO1_CIPHER_PASS=$CIPHER
EOF
)
  printf '%s\n' "$infra_env" | sshb 'sudo tee /etc/collective/infra.env >/dev/null && sudo chmod 600 /etc/collective/infra.env' || die "infra.env write failed"
  # prod.env / edge.env — INPUT keys only; deploy.sh --channel runs
  # render-config.sh --channel --merge on the box to derive the canonical block
  # (per-channel OIDC/public URLs from PRIMARY_SLUG + INSTALLATION_DOMAIN, and
  # assert_channel_db fail-closes on the DB name).
  local ch
  for ch in prod edge; do
    local slug db
    if [ "$ch" = prod ]; then slug=c1; db=collective_prod; else slug=c0; db=collective_edge; fi
    local chan_env; chan_env=$(cat <<EOF
INSTALLATION_DOMAIN=$DRILL_DOMAIN
PRIMARY_SLUG=$slug
COLLECTIVE_SLUGS=c0 c1
CHANNEL=$ch
CHANNEL_ENV_FILE=/etc/collective/$ch.env
DATABASE_URL=postgres://collective:$PGPASS@postgres:5432/$db?sslmode=disable
POSTGRES_PASSWORD=$PGPASS
KEYCLOAK_ADMIN_PASSWORD=$KCPASS
COLLECTIVE_ROOT_KEY=$ROOTKEY
COLLECTIVE_PROVISIONER_SECRET=$PROVSEC
CADDY_ACME_EMAIL=$CADDY_ACME_EMAIL
EOF
)
    # seed.sh (edge only) reads these to set known demo-user passwords instead
    # of aborting the seed non-fatally (which leaves kai@c0 without a Keycloak
    # credential, and the edge login proof failing for real).
    if [ "$ch" = edge ]; then
      chan_env="$chan_env
DEMO_KAI_PASSWORD=$DEMO_KAI_PASSWORD
DEMO_SAM_PASSWORD=$DEMO_SAM_PASSWORD
DEMO_NOOR_PASSWORD=$DEMO_NOOR_PASSWORD
DEMO_PRIYA_PASSWORD=$DEMO_PRIYA_PASSWORD
DEMO_MARCUS_PASSWORD=$DEMO_MARCUS_PASSWORD
DEMO_JO_PASSWORD=$DEMO_JO_PASSWORD"
    fi
    printf '%s\n' "$chan_env" | sshb "sudo tee /etc/collective/$ch.env >/dev/null && sudo chmod 600 /etc/collective/$ch.env" || die "$ch.env write failed"
  done
  rbox "./ensure-shared-network.sh" || die "ensure-shared-network failed"
  pass "env-files + signing key + shared network in place"

  # rbox helper for infra-layer compose (postgres/keycloak/caddy/pgbackrest).
  local INFRA_DC="docker compose -f compose.infra.yml -f compose.infra.box.yml --env-file /etc/collective/infra.env -p collective-infra"
  local BOXPG=collective-infra-postgres-1

  # --- 4/9 restore the REAL repo into the infra Postgres ------------------
  say "4/9  restore postgres from the REAL repo ($PROD_TAG) — read-only"
  rbox "COLLECTIVE_COMPOSE_FILE=/opt/collective/compose.infra.yml COLLECTIVE_COMPOSE_OVERLAY=/opt/collective/compose.infra.box.yml COLLECTIVE_ENV_FILE=/etc/collective/infra.env INFRA_ENV_FILE=/etc/collective/infra.env COLLECTIVE_ENSURE_VOLUMES=/nonexistent RESTORE_SKIP_ARCHIVE_CHECK=1 ./restore.sh $PROD_TAG --yes" \
    || die "restore.sh failed (see box output)"
  pass "restore complete — a single 'collective' database is back (old topology)"

  # --- 5/9 THE TRANSFORM --------------------------------------------------
  say "5/9  restore-transform.sh all — split into collective_prod + keycloak + collective_edge"
  rbox "COLLECTIVE_POSTGRES_CONTAINER=$BOXPG ./restore-transform.sh all" || die "restore-transform.sh failed (identity-safety crux)"
  pass "transform verified on the box"

  # --- 6/9 infra Keycloak + Caddy (against the restored keycloak DB) ------
  say "6/9  bring up infra Keycloak (no import) + Caddy (real ACME on the drill host)"
  # COLLECTIVE_IMAGE_PREFIX/TAG must match what restore.sh used for postgres
  # (v0.5.25 via ghcr.io) — otherwise compose.infra.yml's postgres image
  # interpolation falls back to its dev default (collective-postgres:dev, never
  # pushed to GHCR), and since keycloak depends_on postgres:service_healthy,
  # `up` tries to pull that nonexistent image to reconcile the already-running
  # container against the new (wrong) desired image.
  rbox "INFRA_ENV_FILE=/etc/collective/infra.env COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective- COLLECTIVE_IMAGE_TAG=$PROD_TAG $INFRA_DC up -d keycloak caddy" || die "infra keycloak/caddy up failed"
  local kh w9=0
  while :; do
    kh="$(rbox "docker inspect --format '{{.State.Health.Status}}' collective-infra-keycloak-1 2>/dev/null" | tr -d '[:space:]')"
    [ "$kh" = healthy ] && break
    [ "$w9" -ge 180 ] && die "infra keycloak did not become healthy against the restored DB"
    sleep 5; w9=$((w9+5))
  done
  pass "infra keycloak healthy — serving the RESTORED keycloak DB (no import)"

  # --- 7/9 deploy BOTH channels on their own tags -------------------------
  say "7/9  deploy prod ($PROD_TAG) + edge ($EDGE_TAG) via deploy.sh --channel"
  rbox "SECRET_SOURCE=file COLLECTIVE_PROD_DIR=/opt/collective ./deploy.sh --channel prod $PROD_TAG" || die "prod channel deploy failed"
  rbox "SECRET_SOURCE=file COLLECTIVE_PROD_DIR=/opt/collective ./deploy.sh --channel edge $EDGE_TAG" || die "edge channel deploy failed"
  pass "both channels deployed (prod=$PROD_TAG restored, edge=$EDGE_TAG fresh)"

  # --- 8/9 reseed c0 into edge (best-effort lived-in scenario) ------------
  # The edge migrate already baseline-seeded c0 fresh (the reconciliation
  # decision — fresh, not restored). seed.sh layers the full lived-in scenario
  # via the demo-seed image; non-fatal (the login proof needs only the baseline).
  say "8/9  reseed c0 into edge (fresh; problem 3)"
  if rbox "COLLECTIVE_ENV_FILE=/etc/collective/edge.env ./seed.sh c0 c0.$DRILL_DOMAIN $EDGE_TAG"; then
    pass "c0 reseeded into edge (demo-seed lived-in scenario)"
  else
    note "seed.sh non-fatal miss (edge still has fresh c0 from its own migrate baseline) — login proof unaffected"
  fi

  # --- 9/9 VERIFY — mandatory keycloak-DB proof + both channel logins -----
  say "9/9  verify — mandatory keycloak-DB false-pass guard + both channel logins through Caddy"
  # DB-level guard reads the restored keycloak DB on the box.
  local realms creds
  # chr(44), not ',' — rbox wraps $1 in single quotes on the remote end (see
  # rbox's own comment); a literal quoted comma here breaks that outer quoting.
  realms="$(rbox "docker exec $BOXPG psql -U collective -d keycloak -tAc \"SELECT string_agg(name,chr(44) ORDER BY name) FROM public.realm\"" | tr -d '[:space:]')"
  note "restored keycloak DB realms: ${realms:-<none>}"
  case ",${realms}," in *",$LOGIN_REALM_PROD,"*) pass "restored keycloak DB carries realm '$LOGIN_REALM_PROD' (prod)";; *) fail "realm '$LOGIN_REALM_PROD' missing";; esac
  case ",${realms}," in *",$LOGIN_REALM_EDGE,"*) pass "restored keycloak DB carries realm '$LOGIN_REALM_EDGE' (edge)";; *) fail "realm '$LOGIN_REALM_EDGE' missing";; esac
  creds="$(rbox "docker exec $BOXPG psql -U collective -d keycloak -tAc \"SELECT count(*) FROM public.credential\"" | tr -d '[:space:]')"
  if [ "${creds:-0}" -gt 0 ]; then pass "restored keycloak DB has $creds credential(s)"; else fail "ZERO credentials in restored keycloak DB — false-pass"; fi
  # The two login proofs go through real Caddy (token via /auth + an
  # authenticated gateway GET routed to the channel by host).
  proof_channel "PROD" "$LOGIN_REALM_PROD" "$LOGIN_USER_PROD" "$LOGIN_PASS_PROD" "c1.$DRILL_DOMAIN" "" ""
  proof_channel "EDGE" "$LOGIN_REALM_EDGE" "$LOGIN_USER_EDGE" "$LOGIN_PASS_EDGE" "c0.$DRILL_DOMAIN" "" ""

  # --- saturation tripwire smoke (the §5 sensor is installed on durable boxes
  # by cloud-init; here we prove the shipped script runs on the box) ---------
  if rbox "PG_SAT_CONTAINER=$BOXPG PG_SAT_STATE_FILE=/tmp/pgsat.state ./pg-saturation-sensor.sh --status" >/dev/null 2>&1; then
    pass "§5 saturation sensor runs on the box (durable install via cloud-init timer)"
  else
    note "saturation sensor smoke skipped"
  fi

  write_receipt box
}

# --- dispatch ----------------------------------------------------------------
if [ "$MODE" = local ]; then
  run_local
else
  run_real_box
fi
