#!/usr/bin/env bash
# provision-verify.sh — end-to-end correctness gate for a Collective box (#241).
#
# A stack can poll "healthy" while critically misconfigured: the issuer wrong
# (member/Associate auth silently 401s), the
# platform agents unseeded, the welcome guide or concierge dead. Container
# health proves LIVENESS; this proves CORRECTNESS. A provisioning is not done
# until this is green.
#
# Runs ON THE BOX, like deploy.sh/restore.sh. deploy.sh calls it as its final
# gate; run it standalone as an ongoing health probe (cron / monitoring). It is
# read-only — it asserts, it never changes anything.
#
# Checks:
#   1. COLLECTIVE_ISSUER == GATEWAY_PUBLIC_URL                 (the #241 invariant)
#   2. the gateway actually advertises that issuer            (runtime confirm)
#   3. each collective has its platform trio                  (onboarding-guide,
#      (mirrors provision-collective verify-after, #222)       concierge, agent-builder)
#   4. the welcome guide + concierge actually respond
#   5. backups are real: `pgbackrest check` is green
#   6. Keycloak is durable: on Postgres (`keycloak` schema), not embedded H2 (ADR-0123)
#
# Exit 0 only when every (non-skipped) check passes.
set -uo pipefail

# --- configuration (shared with deploy.sh via env) ---------------------------
# Channel mode (ADR-0163, #520): COLLECTIVE_CHANNEL=prod|edge makes every check
# split-aware. The channel's app services run in compose project
# collective-<channel> (so dc MUST pin -p — without it compose derives a project
# from the cwd, sees no containers, and reports healthy services as
# health='absent'). postgres / keycloak / pgbackrest are NOT channel services:
# they live in the shared infra project (collective-infra), so DB checks go
# through `docker exec` on the infra postgres container. The channel's own
# database is collective_<channel>; Keycloak rides its OWN `keycloak` database
# (default `public` schema — the S2 amendment to ADR-0123), not a `keycloak`
# schema inside the app DB. Without COLLECTIVE_CHANNEL, behaviour is the legacy
# single-stack shape, unchanged.
PROD_DIR="${COLLECTIVE_PROD_DIR:-/opt/collective}"
COMPOSE_FILE="${COLLECTIVE_COMPOSE_FILE:-$PROD_DIR/compose.yml}"
COMPOSE_OVERLAY="${COLLECTIVE_COMPOSE_OVERLAY:-}"
CHANNEL="${COLLECTIVE_CHANNEL:-}"
case "$CHANNEL" in
  ""|prod|edge) ;;
  *) printf 'VERIFY ABORTED: unknown COLLECTIVE_CHANNEL=%s (expected prod|edge)\n' "$CHANNEL" >&2; exit 2 ;;
esac
if [ -n "$CHANNEL" ]; then
  ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/$CHANNEL.env}"
  COMPOSE_PROJECT="${COLLECTIVE_COMPOSE_PROJECT:-collective-$CHANNEL}"
  APP_DB="collective_$CHANNEL"
else
  ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
  COMPOSE_PROJECT="${COLLECTIVE_COMPOSE_PROJECT:-}"
  APP_DB="collective"
fi
INFRA_PG_CONTAINER="${COLLECTIVE_INFRA_PG_CONTAINER:-collective-infra-postgres-1}"
INFRA_PGBACKREST_CONTAINER="${COLLECTIVE_INFRA_PGBACKREST_CONTAINER:-collective-infra-pgbackrest-1}"
STANZA="${PGBACKREST_STANZA:-collective}"
CURL_TIMEOUT="${COLLECTIVE_VERIFY_CURL_TIMEOUT:-10}"
TRIO="onboarding-guide concierge agent-builder"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }

FAILS=0
ok()   { printf '  OK   %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; FAILS=$((FAILS+1)); }
warn() { printf '  WARN %s\n' "$*" >&2; }
die()  { printf '\nVERIFY ABORTED: %s\n' "$*" >&2; exit 2; }

case "${1:-}" in -h|--help) sed -n '2,30p' "$0"; exit 0 ;; esac

[ -f "$COMPOSE_FILE" ] || die "compose file not found at $COMPOSE_FILE"
[ -f "$ENV_FILE" ]     || die "env-file not found at $ENV_FILE"
command -v docker >/dev/null || die "docker not on PATH"

COMPOSE_ARGS=(-f "$COMPOSE_FILE")
read -ra _overlays <<<"$COMPOSE_OVERLAY"
for _o in ${_overlays[@]+"${_overlays[@]}"}; do COMPOSE_ARGS+=(-f "$_o"); done
[ -n "$COMPOSE_PROJECT" ] && COMPOSE_ARGS+=(-p "$COMPOSE_PROJECT")
dc() { docker compose "${COMPOSE_ARGS[@]}" --env-file "$ENV_FILE" "$@"; }

read_env() { grep -m1 "^$1=" "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true; }

# pg DB SQL — one-shot psql against a database. Channel mode: postgres is an
# INFRA-project container (not a service of this channel's compose project), so
# go straight at it with docker exec. Legacy: postgres is a service of the one
# compose project, exec via compose as before.
pg() {
  local db="$1" sql="$2"
  if [ -n "$CHANNEL" ]; then
    docker exec "$INFRA_PG_CONTAINER" psql -U collective -d "$db" -tAc "$sql" 2>/dev/null
  else
    dc exec -T postgres psql -U collective -d "$db" -tAc "$sql" 2>/dev/null
  fi
}

# Poll a compose service's Docker health until 'healthy' or timeout. Fresh-box
# bootstrap races instant checks: provision.sh restarts web right before this
# gate, and the pgbackrest sidecar does stanza-create + the baseline full ASYNC
# after compose up. Echoes 'healthy' + returns 0 on success; else the last state.
wait_health() {
  local svc="$1" timeout="${2:-60}" elapsed=0 h=""
  while [ "$elapsed" -lt "$timeout" ]; do
    h="$(dc ps --format '{{.Service}} {{.Health}}' 2>/dev/null | awk -v s="$svc" '$1==s{print $2}')"
    [ "$h" = "healthy" ] && { printf 'healthy'; return 0; }
    sleep 3; elapsed=$((elapsed + 3))
  done
  printf '%s' "${h:-absent}"; return 1
}

# json_field FIELD — extract a top-level string field from JSON on stdin.
# Prefers jq (installed on the box); falls back to a grep so a missing jq does
# not blind the check.
json_field() {
  if command -v jq >/dev/null 2>&1; then
    jq -r ".$1 // empty"
  else
    grep -oE "\"$1\"[[:space:]]*:[[:space:]]*\"[^\"]*\"" | head -1 | sed -E 's/.*:[[:space:]]*"([^"]*)"/\1/'
  fi
}

# Public base + a curl that pins the request to the box's own Caddy (avoids
# hairpin-NAT and external DNS): scheme/host/port are derived from the env.
PUB="$(read_env GATEWAY_PUBLIC_URL)"
SCHEME="${PUB%%://*}"
HOSTPORT="${PUB#*://}"; HOST="${HOSTPORT%%/*}"
case "$HOST" in
  *:*) PORT="${HOST##*:}"; HOST="${HOST%%:*}" ;;
  *)   PORT=443; [ "$SCHEME" = "http" ] && PORT=80 ;;
esac
# Ingress TLS posture (#519 catch #10): a pre-DNS-flip box's Caddy serves
# INTERNAL certificates (tls-mode-pending.conf — ACME cannot succeed before
# the flip), so the ingress checks accept the internal issuer (-k) in that
# posture ONLY. Everything else these checks prove — TLS handshake, Caddy
# host-routing, channel proxying, the services answering — is identical.
# Default is live/strict; COLLECTIVE_INGRESS_TLS comes from bootstrap.conf
# through deploy.sh.
INGRESS_TLS="${COLLECTIVE_INGRESS_TLS:-live}"
TLS_POSTURE_FLAGS=()
[ "$INGRESS_TLS" = "pending" ] && TLS_POSTURE_FLAGS=(-k)

curl_box()  { curl -fsS  ${TLS_POSTURE_FLAGS[@]+"${TLS_POSTURE_FLAGS[@]}"} --max-time "$CURL_TIMEOUT" --resolve "$HOST:$PORT:127.0.0.1" "$@"; }
http_code() { curl -s -o /dev/null -w '%{http_code}' ${TLS_POSTURE_FLAGS[@]+"${TLS_POSTURE_FLAGS[@]}"} --max-time "$CURL_TIMEOUT" --resolve "$HOST:$PORT:127.0.0.1" "$1"; }

printf '\nprovision-verify — %s\n' "$PUB"
if [ "$INGRESS_TLS" = "pending" ]; then
  printf '  NOTE ingress TLS posture: pending — pre-DNS-flip box, internal CA accepted for ingress checks (#519 catch #10)\n'
fi

# --- 1. issuer config: COLLECTIVE_ISSUER == GATEWAY_PUBLIC_URL ----------------
step "Issuer config (#241 invariant)"
ISS="$(read_env COLLECTIVE_ISSUER)"
GPU="$(read_env GATEWAY_PUBLIC_URL)"
if [ -z "$ISS" ] || [ -z "$GPU" ]; then
  fail "COLLECTIVE_ISSUER and/or GATEWAY_PUBLIC_URL missing from $ENV_FILE"
elif [ "$ISS" != "$GPU" ]; then
  fail "COLLECTIVE_ISSUER=$ISS != GATEWAY_PUBLIC_URL=$GPU — member/call-token auth would 401 for all (set COLLECTIVE_ISSUER to the gateway's public url; deploy.sh self-heal does this, #241)"
else
  ok "COLLECTIVE_ISSUER == GATEWAY_PUBLIC_URL ($ISS)"
fi

# --- 2. runtime confirm: the gateway advertises that issuer ------------------
# Registry already fails closed on a gateway/registry issuer skew at boot (#218),
# so a healthy registry corroborates this. We still fetch the well-known so a
# wrong-iss gateway is caught directly. A transport failure (e.g. ACME cert still
# warming on a brand-new box) is a WARN, not a FAIL — the retrying deploy loop
# clears it; a reachable-but-mismatched issuer is a hard FAIL.
step "Issuer advertised by the gateway"
CFG_URL="$SCHEME://$HOST/v1/.well-known/collective-configuration"
if ADV="$(curl_box "$CFG_URL" 2>/dev/null | json_field issuer)" && [ -n "$ADV" ]; then
  if [ "$ADV" = "$ISS" ]; then
    ok "gateway mints iss=$ADV (matches COLLECTIVE_ISSUER)"
  else
    fail "gateway advertises iss=$ADV but COLLECTIVE_ISSUER=$ISS — every verification would fail (#218/#241)"
  fi
else
  warn "could not read $CFG_URL (ingress/cert not ready?) — relying on the env check + registry boot cross-check"
fi

# --- 3. platform trio per collective (mirrors #222 verify-after) -------------
step "Platform trio per collective"
SLUGS="$(pg "$APP_DB" 'SELECT slug FROM collectives ORDER BY slug' || true)"
if [ -z "$SLUGS" ]; then
  fail "could not list collectives in $APP_DB (is postgres up?) — cannot verify the platform trio"
else
  want=""; for a in $TRIO; do want="$want,'$a'"; done; want="${want#,}"  # 'onboarding-guide','concierge','agent-builder'
  while IFS= read -r slug; do
    [ -n "$slug" ] || continue
    n="$(pg "$APP_DB" \
      "SELECT count(*) FROM agents a JOIN collectives c ON c.id = a.collective_id
       WHERE c.slug = '$slug' AND a.owner_scope = 'collective' AND a.name IN ($want)" || echo 0)"
    n="$(printf '%s' "$n" | tr -d '[:space:]')"
    if [ "$n" = "3" ]; then
      ok "collective '$slug' has its trio (onboarding-guide, concierge, agent-builder)"
    else
      fail "collective '$slug' trio incomplete ($n/3) — run provision-collective (#222)"
    fi
  done <<<"$SLUGS"
fi

# --- 3b. declared collectives present + host-routable (ADR-0112) --------------
# The manifest (SSM) declares which collectives the box should have. Each must
# exist in the DB WITH its hostname — web routes host→collective on that column,
# so a missing or hostname-less row sends that collective to the c0 fallback (the
# "c1 login redirects to c0" symptom). Reads SSM via the instance role. WARN (not
# FAIL) if the manifest is absent — a box may legitimately run tenant-less; a
# declared-but-missing/misrouted collective is a hard FAIL. Channel mode asserts
# only THIS channel's tenants (c0→edge, every other slug→prod — the #520 rule):
# the other channel's tenants legitimately do not exist in this channel's DB.
step "Declared collectives present + host-routable (ADR-0112${CHANNEL:+, channel $CHANNEL})"
MANIFEST="$(aws ssm get-parameter --region "${AWS_DEFAULT_REGION:-us-east-1}" \
  --name /collective/prod/COLLECTIVES_MANIFEST --query Parameter.Value --output text 2>/dev/null || true)"
if [ -z "$MANIFEST" ] || [ "$MANIFEST" = "None" ]; then
  warn "no COLLECTIVES_MANIFEST in SSM — skipping declared-tenant check (running tenant-less?)"
elif ! command -v python3 >/dev/null 2>&1; then
  warn "python3 not available — skipping manifest cross-check"
else
  while IFS='|' read -r slug host; do
    [ -n "$slug" ] || continue
    got="$(pg "$APP_DB" "SELECT coalesce(hostname,'') FROM collectives WHERE slug='$slug'" | tr -d '[:space:]' || true)"
    if [ -z "$got" ]; then
      fail "declared collective '$slug' is MISSING from $APP_DB.collectives — run provision (converge)"
    elif [ "$got" != "$host" ]; then
      fail "collective '$slug' hostname='$got' != manifest '$host' — host routing will misroute to the c0 fallback"
    else
      ok "collective '$slug' present + host-routable ($host)"
    fi
  done < <(printf '%s' "$MANIFEST" | python3 -c "
import json, sys
channel = '$CHANNEL'
for c in json.load(sys.stdin).get('collectives', []):
    if channel and ('edge' if c.get('slug') == 'c0' else 'prod') != channel:
        continue
    print(c['slug'] + '|' + c.get('hostname', ''))")
fi

# --- 4. welcome guide + concierge actually respond ---------------------------
# Through Caddy: /health -> gateway, / -> web (the welcome surface). Concierge
# has no public route, so its own healthcheck (node fetch /health) is the proof
# it serves. web/gateway health is re-confirmed the same way.
step "Welcome guide + concierge respond"
code="$(http_code "$SCHEME://$HOST/health" || echo 000)"
case "$code" in
  200) ok "gateway /health -> $code (via ingress)" ;;
  *)   fail "gateway /health -> $code via $SCHEME://$HOST/health" ;;
esac
code="$(http_code "$SCHEME://$HOST/" || echo 000)"
case "$code" in
  2??|3??) ok "web / (welcome surface) -> $code (via ingress)" ;;
  *)       fail "web / -> $code via $SCHEME://$HOST/ — the welcome guide surface is not serving" ;;
esac
for svc in concierge web; do
  # web is restarted by provision.sh's host-routing re-prime right before this
  # gate, so it is briefly 'starting' — wait for it rather than instant-checking.
  h="$(wait_health "$svc" 90)"
  if [ "$h" = "healthy" ]; then
    ok "$svc container healthy (serving /health)"
  else
    fail "$svc container health='$h' — it is not responding (waited 90s)"
  fi
done

# --- 5. backups are real (degraded-aware, ADR-0108) --------------------------
# When deploy.sh's backup gate could not prove the repo, the box runs
# archive_mode=off BY DESIGN (fail-degraded + paged) — a known, alerted state,
# not a verify failure. Only assert `pgbackrest check` when archiving is actually
# on; otherwise report the degraded state without failing the end-to-end gate
# (else an unproven backend re-blocks the deploy of its own fix — the v0.5.3 hang).
step "Backups (pgbackrest check)"
_archive_mode="$(pg "$APP_DB" 'show archive_mode' | tr -d '[:space:]' || true)"
if [ "${COLLECTIVE_SKIP_BACKUP_CHECK:-0}" = "1" ]; then
  warn "skipped (COLLECTIVE_SKIP_BACKUP_CHECK=1)"
elif [ "$_archive_mode" = off ]; then
  warn "archiving is OFF (degraded) — repo not proven at deploy; already paged (ADR-0108). PITR unavailable until the repo is fixed + redeployed."
else
  # archiving is ON: the sidecar bootstraps the stanza + baseline full ASYNC after
  # compose up (minutes on a fresh repo). Wait for it to report healthy before
  # asserting, so a fresh box isn't failed merely for still bootstrapping. Sidecar
  # healthy = stanza-create + check + baseline full already succeeded. Channel
  # mode: the sidecar is an INFRA-project container, not a channel service —
  # wait on + exec the container directly.
  if [ -n "$CHANNEL" ]; then
    _pgbh=""; _elapsed=0
    while [ "$_elapsed" -lt 240 ]; do
      _pgbh="$(docker inspect --format '{{.State.Health.Status}}' "$INFRA_PGBACKREST_CONTAINER" 2>/dev/null || true)"
      [ "$_pgbh" = "healthy" ] && break
      sleep 3; _elapsed=$((_elapsed + 3))
    done
    _pgb_check() { docker exec "$INFRA_PGBACKREST_CONTAINER" pgbackrest --stanza="$STANZA" check >/dev/null 2>&1; }
  else
    _pgbh="$(wait_health pgbackrest 240)"
    _pgb_check() { dc run --rm --no-deps pgbackrest pgbackrest --stanza="$STANZA" check >/dev/null 2>&1; }
  fi
  if _pgb_check; then
    ok "stanza '$STANZA' archiving proven (PITR window intact)"
  else
    fail "pgbackrest check failed for stanza '$STANZA' (sidecar health='${_pgbh:-absent}') with archive_mode='${_archive_mode:-unknown}' — the box has no provable restore path"
  fi
fi

# --- 6. Keycloak is durable: backed by Postgres, not H2 (ADR-0123) -----------
# The whole point of ADR-0123: the identity store (realms + member credentials)
# must ride the app Postgres so pgBackRest covers it. Prove it by asserting
# Keycloak's own tables live in Postgres — the `master` realm is always present
# once Keycloak has initialised against Postgres. If the table is absent,
# Keycloak is still on embedded H2 (un-backed) or never booted against PG — a
# hard FAIL: a box can look healthy while its logins are one volume loss from
# gone. Realm list + user count are reported for visibility; a tenant-less box
# legitimately has only `master`, so we do NOT fail on count. Where the tables
# live depends on the topology: split (channel mode) = Keycloak's OWN `keycloak`
# DATABASE, default `public` schema (the S2 amendment); legacy = the `keycloak`
# SCHEMA inside the shared `collective` DB.
step "Keycloak durable (Postgres-backed, ADR-0123)"
if [ -n "$CHANNEL" ]; then
  _kc_db="keycloak"; _kc_rel="public.realm"; _kc_users_rel="public.user_entity"
else
  _kc_db="collective"; _kc_rel="keycloak.realm"; _kc_users_rel="keycloak.user_entity"
fi
_kc_realm_tbl="$(pg "$_kc_db" "SELECT to_regclass('$_kc_rel') IS NOT NULL" | tr -d '[:space:]' || true)"
if [ "$_kc_realm_tbl" != "t" ]; then
  fail "$_kc_rel not found in Postgres (db $_kc_db) — Keycloak is NOT on the backed-up datastore (still embedded H2, or never booted against PG). Run docs/runbooks/change/keycloak-postgres-migration.md"
else
  _kc_realms="$(pg "$_kc_db" \
    "SELECT string_agg(name, ', ' ORDER BY name) FROM $_kc_rel" | sed 's/^[[:space:]]*//' || true)"
  _kc_users="$(pg "$_kc_db" \
    "SELECT count(*) FROM $_kc_users_rel" | tr -d '[:space:]' || echo 0)"
  case ",${_kc_realms//, /,}," in
    *,master,*) ok "Keycloak on Postgres — realms: ${_kc_realms:-master}; member rows: ${_kc_users:-0} (rides pgBackRest)" ;;
    *) fail "keycloak.realm exists but has no 'master' realm — Keycloak did not initialise correctly against Postgres" ;;
  esac
fi

# --- verdict -----------------------------------------------------------------
step "Verdict"
if [ "$FAILS" -eq 0 ]; then
  ok "all checks green — the box is correct end to end"
  exit 0
fi
fail "$FAILS check(s) failed — the box is NOT correct (see above)"
exit 1
