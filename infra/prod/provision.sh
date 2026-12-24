#!/usr/bin/env bash
# provision.sh — converge the box's tenants to the declared manifest (ADR-0112).
#
# Runs ON THE BOX, called by deploy.sh right after the stack is rolled (up -d)
# but BEFORE the health poll and the verify gate — not after (#546). Realm
# creation happens here, so a channel's gateway (which needs its realm to prime
# JWKS at startup) can find it during its own retry-with-backoff window instead
# of deadlocking against an empty Keycloak on a virgin box. Thin by design: the
# real work is the provision-partner `converge`
# mode (idempotent, verify-after, unit-tested). This script only wires SSM → the
# container:
#   1. read COLLECTIVES_MANIFEST from SSM (no manifest → nothing to do, exit 0),
#   2. ensure an OWNER_<SLUG>_PASSWORD in SSM for each declared owner (generate
#      the first time, so show-credentials.sh can retrieve it later),
#   3. run `converge` as a throwaway container on the compose network,
#   4. restart web so its host→collective routing map picks up new collectives.
#
# Channel dimension (ADR-0163, #520). Under the two-channel split each channel
# owns its own database, so converging the FULL manifest against one channel's
# env routes the other channel's tenants at the wrong database (the first edge
# deploy tried to create c1 in collective_edge and aborted the rollout). THE
# DECISION: each `deploy.sh --channel X` converges ONLY its own channel's
# tenants — `provision.sh --channel prod|edge` filters the manifest by the one
# channel rule (slug c0 → edge, every other slug → prod; the same special-case
# seed.sh and the Caddy routes encode). The no-manifest-change reconcile path
# (autoupdate.sh) loops both channels. Without --channel, behaviour is the
# legacy single-stack shape, unchanged. In channel mode the converge container
# joins the channel's own default network AND collective-shared — postgres/
# keycloak live on the shared infra network (S2/S4), so the bare `postgres`
# hostname only resolves there (same fix as seed.sh in #514).
#
# Secrets never hit the command line: the manifest + owner passwords are passed
# through a mode-600 temp env-file that is removed on exit.
set -euo pipefail

CHANNEL=""
if [ "${1:-}" = "--channel" ]; then
  CHANNEL="${2:-}"
  case "$CHANNEL" in
    prod|edge) ;;
    *) echo "provision.sh: --channel needs prod|edge (got '$CHANNEL')" >&2; exit 1 ;;
  esac
  shift 2
fi

if [ -n "$CHANNEL" ]; then
  TAG="${1:-$(cat "/opt/collective/$CHANNEL.VERSION" 2>/dev/null || true)}"
  [ -n "$TAG" ] || { echo "provision.sh: no tag given and no /opt/collective/$CHANNEL.VERSION" >&2; exit 1; }
else
  TAG="${1:-$(cat /opt/collective/VERSION 2>/dev/null || true)}"
  [ -n "$TAG" ] || { echo "provision.sh: no tag given and no /opt/collective/VERSION" >&2; exit 1; }
fi

REGION="${AWS_DEFAULT_REGION:-us-east-1}"
SSM_PREFIX="/collective/prod"
KMS_KEY="${COLLECTIVE_KMS_KEY:-alias/collective-secrets}"
KEYCLOAK_BASE="${COLLECTIVE_KEYCLOAK_BASE:-http://keycloak:8080/auth}"
# shellcheck source=release-lib.sh
. "$(cd "$(dirname "$0")" && pwd)/release-lib.sh"
PP_IMAGE="${COLLECTIVE_PP_IMAGE:-$(release_image provision-partner "$TAG")}"
if [ -n "$CHANNEL" ]; then
  ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/$CHANNEL.env}"
  NETWORK="${COLLECTIVE_NETWORK:-collective-${CHANNEL}_default}"
  WEB_CONTAINER="${COLLECTIVE_WEB_CONTAINER:-collective-$CHANNEL-web-1}"
  # postgres/keycloak resolve on the shared infra network only (S2/S4).
  EXTRA_NETWORKS=(--network collective-shared)
else
  ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"
  NETWORK="${COLLECTIVE_NETWORK:-collective-prod_default}"
  WEB_CONTAINER="${COLLECTIVE_WEB_CONTAINER:-collective-prod-web-1}"
  EXTRA_NETWORKS=()
fi

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nPROVISION ABORTED: %s\n' "$*" >&2; exit 1; }

command -v aws >/dev/null 2>&1     || die "aws CLI not on PATH"
command -v docker >/dev/null 2>&1  || die "docker not on PATH"
command -v python3 >/dev/null 2>&1 || die "python3 not on PATH (needed to parse the manifest)"

step "Tenant provisioning (converge to manifest${CHANNEL:+, channel $CHANNEL})"
MANIFEST="$(aws ssm get-parameter --region "$REGION" --name "$SSM_PREFIX/COLLECTIVES_MANIFEST" \
  --query Parameter.Value --output text 2>/dev/null || true)"
if [ -z "$MANIFEST" ] || [ "$MANIFEST" = "None" ]; then
  log "no COLLECTIVES_MANIFEST in SSM — nothing to provision (the stack runs without tenants)"
  exit 0
fi

# Compact to one line so it fits docker's KEY=value env-file format (and validates JSON).
MANIFEST_COMPACT="$(printf '%s' "$MANIFEST" | python3 -c 'import json,sys; print(json.dumps(json.load(sys.stdin),separators=(",",":")))')" \
  || die "COLLECTIVES_MANIFEST is not valid JSON"

# Channel filter (#520): keep only THIS channel's tenants. The channel rule is
# slug-based and matches seed.sh / the Caddy routes: c0 rides edge, every other
# slug rides prod. The filtered manifest is what converge (and the owner-password
# and seed loops below) see, so a channel deploy can never touch the other
# channel's tenants — by construction, not by care.
if [ -n "$CHANNEL" ]; then
  MANIFEST_COMPACT="$(printf '%s' "$MANIFEST_COMPACT" | python3 -c '
import json, sys
channel = sys.argv[1]
m = json.load(sys.stdin)
m["collectives"] = [c for c in m.get("collectives", [])
                    if ("edge" if c.get("slug") == "c0" else "prod") == channel]
print(json.dumps(m, separators=(",", ":")))
' "$CHANNEL")" || die "channel filter failed on COLLECTIVES_MANIFEST"
  if [ "$(printf '%s' "$MANIFEST_COMPACT" | python3 -c 'import json,sys; print(len(json.load(sys.stdin).get("collectives",[])))')" = "0" ]; then
    log "manifest declares no tenants on the $CHANNEL channel — nothing to provision"
    exit 0
  fi
fi

# Temp env-file (mode 600, removed on exit) carries the manifest, the Keycloak
# base, and each owner password — passed via --env-file, never the command line.
TMP_ENV="$(mktemp)"
trap 'rm -f "$TMP_ENV"' EXIT
chmod 600 "$TMP_ENV"
printf 'COLLECTIVES_MANIFEST=%s\n' "$MANIFEST_COMPACT" >>"$TMP_ENV"
printf 'KEYCLOAK_BASE=%s\n'        "$KEYCLOAK_BASE"     >>"$TMP_ENV"

while IFS= read -r slug; do
  [ -n "$slug" ] || continue
  key="OWNER_$(printf '%s' "$slug" | tr '[:lower:]-' '[:upper:]_')_PASSWORD"
  val="$(aws ssm get-parameter --region "$REGION" --name "$SSM_PREFIX/$key" \
    --with-decryption --query Parameter.Value --output text 2>/dev/null || true)"
  if [ -z "$val" ] || [ "$val" = "None" ]; then
    val="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 24)"
    aws ssm put-parameter --region "$REGION" --name "$SSM_PREFIX/$key" \
      --type SecureString --key-id "$KMS_KEY" --value "$val" >/dev/null
    log "generated $key (stored in SSM — retrieve with show-credentials.sh)"
  fi
  printf '%s=%s\n' "$key" "$val" >>"$TMP_ENV"
done < <(printf '%s' "$MANIFEST_COMPACT" | python3 -c 'import json,sys; [print(c["slug"]) for c in json.load(sys.stdin).get("collectives",[]) if c.get("owner")]')

docker pull "$PP_IMAGE" >/dev/null 2>&1 || log "pull $PP_IMAGE failed — using the cached image if present"

# Idempotent + verify-after, so running it every deploy is safe and self-healing:
# a missing collective/owner is created; a present one is skipped. converge runs
# realm-init per collective internally (ADR-0121 realm reconcile: the hardcoded
# collective_id mapper + the collective-provisioner client the gateway uses to
# create invited members' logins), so realms self-heal on every deploy. The
# COLLECTIVE_PROVISIONER_SECRET + KEYCLOAK_ADMIN_PASSWORD ride the env-file.
docker run --rm --network "$NETWORK" ${EXTRA_NETWORKS[@]+"${EXTRA_NETWORKS[@]}"} --env-file "$ENV_FILE" --env-file "$TMP_ENV" \
  "$PP_IMAGE" converge --keycloak-base "$KEYCLOAK_BASE" \
  || die "converge failed — tenants not fully reconciled (see output above)"

# web builds its host→collective routing map ONCE at startup; restart so a newly
# created collective routes to its own realm instead of the c0 fallback.
step "Re-prime web host routing"
if docker restart "$WEB_CONTAINER" >/dev/null 2>&1; then
  log "restarted $WEB_CONTAINER"
else
  log "could not restart $WEB_CONTAINER (not running?) — routing may lag until it restarts"
fi

# --- demo seed (seed:true collectives only) ----------------------------------
# Each seed:true collective (c0 — never a real one) gets its demo data, once
# (seed.sh is marker-gated + demo-seed is idempotent). Runs after converge so the
# collective, realm, and personas exist.
SEED_SCRIPT="${COLLECTIVE_SEED_SCRIPT:-$(dirname "$0")/seed.sh}"
if [ -x "$SEED_SCRIPT" ]; then
  while IFS='|' read -r seed_slug seed_host; do
    [ -n "$seed_slug" ] || continue
    "$SEED_SCRIPT" "$seed_slug" "$seed_host" "$TAG" || die "demo seed failed for $seed_slug"
  done < <(printf '%s' "$MANIFEST_COMPACT" | python3 -c 'import json,sys; [print(c["slug"]+"|"+c.get("hostname","")) for c in json.load(sys.stdin).get("collectives",[]) if c.get("seed")]')
else
  log "no seed script at $SEED_SCRIPT — skipping demo seed"
fi

printf '\n  OK   tenants converged to the manifest\n'
