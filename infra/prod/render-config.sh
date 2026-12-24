#!/usr/bin/env bash
# render-config.sh — the single source of canonical, non-secret box config (#241).
#
# Every non-secret value the stack needs is DERIVED from one declared input,
# INSTALLATION_DOMAIN (plus optional PRIMARY_SLUG / COLLECTIVE_SLUGS). Issuer,
# public URLs, ports, CORS origins, Caddy hosts: all reproducible from the
# domain. Because the values are derived, they can be RE-ASSERTED on every
# deploy — that is the self-heal half of #241. A box that booted with a stale
# COLLECTIVE_ISSUER (e.g. the internal gateway URL) heals
# the next time deploy.sh runs `render-config.sh --merge`.
#
# This script owns NO secrets. Secrets and operator knobs (ANTHROPIC_MODEL,
# CADDY_ACME_EMAIL, channel creds, DATABASE_URL) live in /etc/collective/env,
# written from the secret source, and are PRESERVED untouched by --merge.
#
# Modes:
#   render-config.sh                emit the canonical block to stdout
#                                   (reads INSTALLATION_DOMAIN from the env)
#   render-config.sh --merge FILE   re-assert canonical keys over an existing
#                                   env-file, preserving everything else; the
#                                   merged result is printed to stdout
#   render-config.sh --diff  FILE   print only the canonical keys whose value
#                                   would change in FILE (drift report; the
#                                   keys are non-secret, so safe to log)
#
# In --merge/--diff the declared inputs are read FROM the file, so callers need
# pass nothing but the path.
#
# Channel dimension (ADR-0163 S2). The prod stack is split into two app-service
# CHANNELS (prod / edge) sharing one infra layer (compose.infra.yml); each
# channel has its OWN env-file and its OWN database (collective_prod /
# collective_edge). A leading `--channel prod|edge` flag targets a channel:
#   render-config.sh --channel prod --merge FILE
# In channel mode the canonical block gains a COLLECTIVE_CHANNEL marker, scopes
# OIDC_ISSUER_URLS to the realm(s) that channel actually serves (ADR-0163 §1:
# c0 -> edge, everything else -> prod; #546 — a channel trusting every realm is
# what deadlocked a virgin box's gateway against an empty Keycloak), and
# --merge/--diff additionally FAIL CLOSED if the file's (preserved, secret)
# DATABASE_URL does not name the channel's own database collective_<channel>.
# That render-time guard is the config-layer half of the edge-DB isolation
# invariant (ADR-0163's highest-blast-radius safety property): a prod env-file
# can never be rendered while pointing at the edge database, and vice versa.
# The DB *password* stays a preserved secret — the canonical block still owns no
# secrets; it owns only the non-secret database NAME check. Shared infra config
# (POSTGRES_PASSWORD, KEYCLOAK_ADMIN_PASSWORD) lives in the infra env-file and is
# NOT rendered here (pure secrets, nothing to derive). Non-channel invocations
# are unchanged — the flag is purely additive.
#
# NOTE (Phase C seam — NOT this slice): deploy.sh gains channel awareness in S3,
# where it must invoke this script once per channel (`--channel prod --merge
# /etc/collective/prod.env`, `--channel edge --merge /etc/collective/edge.env`)
# and must NEVER let a prod deploy target the edge env-file/DB. The fail-closed
# DB-name check below is what makes a mis-wired deploy abort instead of migrating
# the wrong database.
set -euo pipefail

MARKER_BEGIN='# >>> collective canonical config — managed by render-config.sh (#241), do not edit >>>'
MARKER_END='# <<< collective canonical config <<<'

CANON_TMP=""
trap '[ -n "$CANON_TMP" ] && rm -f "$CANON_TMP"' EXIT

die() { printf 'render-config: %s\n' "$*" >&2; exit 1; }

# read_var KEY FILE — first value of KEY in an env-file (KEY=value), or empty.
read_var() {
  grep -m1 "^$1=" "$2" 2>/dev/null | cut -d= -f2- || true
}

# channel_db_name CHANNEL — the database a channel owns. The one place the
# name mapping lives, so the compose files, this script and any Phase-C deploy
# wiring agree by construction.
channel_db_name() { printf 'collective_%s' "$1"; }

# slug_channel SLUG — which channel serves this realm (ADR-0163 §1: edge
# carries c0 only, prod carries everything else). Matches provision.sh's and
# seed.sh's identical special-case rule; the one place it's spelled out for
# the config layer.
slug_channel() { if [ "$1" = c0 ]; then printf edge; else printf prod; fi; }

# emit_canonical — print the derived, non-secret config. Inputs come from the
# environment: INSTALLATION_DOMAIN (required), PRIMARY_SLUG (default c0),
# COLLECTIVE_SLUGS (default "c0 c1"), and (optional) CHANNEL for the per-channel
# marker.
emit_canonical() {
  local domain="${INSTALLATION_DOMAIN:?INSTALLATION_DOMAIN is required (e.g. collectives.eyelock.net)}"
  local primary="${PRIMARY_SLUG:-c0}"
  local slugs="${COLLECTIVE_SLUGS:-c0 c1}"
  local primary_url="https://${primary}.${domain}"
  local channel="${CHANNEL:-}"

  # Per-realm derivations (issuer URLs, redirect/origin allow-lists, Caddy hosts).
  # OIDC_ISSUER_URLS is scoped to the realms THIS CHANNEL SERVES (ADR-0163 §1,
  # closing #546): a channel's gateway must trust only its own realm(s), or a
  # virgin box deadlocks — every channel's auth.NewMulti fails closed until
  # ALL realms across BOTH channels exist, but each channel's provision.sh only
  # ever creates its own. In non-channel (legacy single-stack) mode every realm
  # is still trusted, unchanged. Everything else here (redirect/origin allow-
  # lists, Caddy hosts) stays box-wide on purpose — Keycloak client config and
  # Caddy routing are infra-layer concerns that need every realm regardless of
  # which channel's env-file happens to carry the rendered value.
  local oidc_issuer_urls="" redirect_uris="" web_origins="" caddy_hosts=""
  for slug in $slugs; do
    if [ -z "$channel" ] || [ "$(slug_channel "$slug")" = "$channel" ]; then
      oidc_issuer_urls+="https://${slug}.${domain}/auth/realms/${slug},"
    fi
    redirect_uris+="https://${slug}.${domain}/*,"
    web_origins+="https://${slug}.${domain},"
    caddy_hosts+="${slug}.${domain}, "
  done
  oidc_issuer_urls="${oidc_issuer_urls%,}"
  redirect_uris="${redirect_uris%,}"
  web_origins="${web_origins%,}"
  caddy_hosts="${caddy_hosts%, }"

  # Per-channel marker (ADR-0163 S2). Present only in channel mode; identifies
  # which app-service channel this env-file drives. Non-secret; the channel's
  # own database is collective_<channel> and the fail-closed DB-name check in
  # merge/diff enforces that the (secret, preserved) DATABASE_URL agrees.
  local channel_block=""
  if [ -n "$channel" ]; then
    channel_block="# Channel identity (ADR-0163 S2) — this env-file drives the '${channel}'
# app-service channel, whose own database is $(channel_db_name "$channel").
COLLECTIVE_CHANNEL=${channel}
"
  fi

  cat <<EOF
${channel_block}# OIDC (Keycloak) — partner login. One realm per collective; JWKS fetched
# internally so boot does not depend on Caddy/ACME (ADR-0104).
OIDC_ISSUER_URLS=${oidc_issuer_urls}
OIDC_ISSUER_URL=https://${primary}.${domain}/auth/realms/${primary}
OIDC_JWKS_BASE_URL=http://keycloak:8080
OIDC_AUDIENCE=collective-platform
OIDC_CLIENT_ID=collective-platform

# Collective token issuer — MUST equal the gateway's PUBLIC url. The gateway
# mints iss=GATEWAY_PUBLIC_URL into every collective-signed token; a skew here
# 401s all member/call-token verification (#218/#241). JWKS is fetched over the
# internal network via COLLECTIVE_JWKS_BASE_URL.
COLLECTIVE_ISSUER=${primary_url}
COLLECTIVE_JWKS_BASE_URL=http://gateway:7100

# Keycloak realm wiring (admin user is fixed; password is a secret in the env).
KEYCLOAK_ADMIN=admin
KEYCLOAK_REALM_IMPORT=false
# Internal Keycloak base the gateway uses to provision invited members' logins
# (ADR-0121). MUST carry the /auth context-root (KC_HTTP_RELATIVE_PATH) — without
# it the provisioner's token + admin-API calls 404 and activation fails. Distinct
# from OIDC_JWKS_BASE_URL (JWKS fetch), which the auth lib path-builds itself.
KEYCLOAK_URL=http://keycloak:8080/auth
KC_PARTNER_REDIRECT_URIS=${redirect_uris}
KC_PARTNER_WEB_ORIGINS=${web_origins}

# Channels — non-secret defaults; SMTP_HOST and SLACK_BOT_TOKEN are secrets.
SLACK_API_BASE=https://slack.com/api
SMTP_PORT=587
SMTP_FROM=noreply@${domain}

# Service mesh — internal hostnames + ports, plus the public base each service
# advertises (all the primary host: one shared stack, realm-per-collective).
GATEWAY_PORT=7100
GATEWAY_URL=http://gateway:7100
GATEWAY_PUBLIC_URL=${primary_url}
REGISTRY_PORT=7101
REGISTRY_URL=http://registry:7101
REGISTRY_PUBLIC_URL=${primary_url}
REGISTRY_GIT_URL=${primary_url}
METER_PORT=7300
METER_URL=http://meter:7300
METER_PUBLIC_URL=${primary_url}
NOTIFIER_PORT=7400
WEB_PORT=7500
WEB_PUBLIC_URL=${primary_url}
CONCIERGE_PORT=7200
CONCIERGE_URL=http://concierge:7200
CONCIERGE_PUBLIC_URL=${primary_url}
COLLECTIVE_MCP_URL=http://collective-mcp:7201
COLLECTIVE_MCP_PORT=7201
# Security shield sidecar (ADR-0145). Single stack: compose.yml's own service.
# Split box (ADR-0163): the INFRA-layer service, resolved by both channel
# gateways over the collective-shared network.
SECURITY_SCANNER_URL=http://security-scanner:7700

# Cadences + docs root.
DOCS_DIR=/docs
DEMAND_RETENTION_SWEEP_SECONDS=3600
FORUM_RETENTION_DAYS=180
FORUM_RETENTION_SWEEP_SECONDS=3600
NOTIFIER_POLL_INTERVAL=500ms

# Ingress — every collective host on this installation.
CADDY_SITE_ADDRESS=${caddy_hosts}

# Safety — never seed in prod.
COLLECTIVE_SEED=false
EOF
}

# canonical_keys CANON_FILE — the KEY names emit_canonical produced.
canonical_keys() {
  grep -oE '^[A-Za-z_][A-Za-z0-9_]*=' "$1" | tr -d '='
}

# merge CANON_FILE ENV_FILE — print ENV_FILE with the canonical block re-asserted:
# every line OUTSIDE the managed block is kept verbatim (the preamble AND any
# operator lines after it) EXCEPT lines assigning a canonical key (dropped, so a
# stale inline value cannot win); the old managed block is removed and re-appended
# fresh. Operator secrets past the block survive: without COLLECTIVE_
# PROVISIONER_SECRET the gateway boots unprovisioned and partner-invite
# activation returns 503. Idempotent: a second run produces identical bytes, so
# `docker compose up` sees no env change and recreates nothing.
merge() {
  local canon="$1" env_file="$2"
  awk -v marker_begin="$MARKER_BEGIN" -v marker_end="$MARKER_END" '
    # Pass 1: collect canonical keys + buffer the canonical block.
    FNR==NR {
      if ($0 ~ /^[A-Za-z_][A-Za-z0-9_]*=/) { k=$0; sub(/=.*/,"",k); owned[k]=1 }
      canon[++cn]=$0
      next
    }
    # Pass 2: the existing env-file. Drop ONLY the managed block (marker_begin..
    # marker_end inclusive) so it is re-appended fresh, not duplicated — keep
    # every other line, including operator secrets placed AFTER the block.
    {
      if ($0 == marker_begin) { inblock=1; next }
      if (inblock) { if ($0 == marker_end) inblock=0; next }
      if ($0 ~ /^[A-Za-z_][A-Za-z0-9_]*=/) { k=$0; sub(/=.*/,"",k); if (k in owned) next }
      pre[++pn]=$0
    }
    END {
      # Trim trailing blank lines from the preamble for a tidy seam.
      while (pn>0 && pre[pn] ~ /^[[:space:]]*$/) pn--
      for (i=1;i<=pn;i++) print pre[i]
      print ""
      print marker_begin
      for (i=1;i<=cn;i++) print canon[i]
      print marker_end
    }
  ' "$canon" "$env_file"
}

# diff CANON_FILE ENV_FILE — report canonical keys whose value differs from the
# env-file (or are absent). Values are non-secret, so printing them is safe and
# makes a self-heal visible in the deploy log.
diff_report() {
  local canon="$1" env_file="$2" changed=0 line key newval oldval
  while IFS= read -r line; do
    case "$line" in
      [A-Za-z_]*=*) ;;
      *) continue ;;
    esac
    key="${line%%=*}"
    newval="${line#*=}"
    oldval="$(read_var "$key" "$env_file")"
    if [ "$oldval" != "$newval" ]; then
      changed=1
      if grep -q "^${key}=" "$env_file" 2>/dev/null; then
        printf '  ~ %s: %s -> %s\n' "$key" "$oldval" "$newval"
      else
        printf '  + %s=%s\n' "$key" "$newval"
      fi
    fi
  done <"$canon"
  [ "$changed" -eq 0 ] && printf '  (no drift — canonical config already in place)\n'
  return 0
}

# db_name_from_url URL — the database name in a postgres DSN. Handles the query
# string (?sslmode=…) and is empty for a URL with no path.
#   postgres://collective:pass@postgres:5432/collective_prod?sslmode=disable → collective_prod
db_name_from_url() {
  local rest="${1##*/}"   # everything after the last slash: DBNAME?query
  printf '%s' "${rest%%\?*}"
}

# assert_channel_db CHANNEL FILE — fail closed unless FILE's DATABASE_URL names
# the channel's own database. This is the render-time enforcement of the
# edge-DB isolation invariant (ADR-0163): rendering a prod env-file that points
# at collective_edge (or vice versa) aborts here, before any deploy/migrate can
# act on the wrong database. A file with no DATABASE_URL yet (first render, the
# secret arrives later) is allowed through — the check re-runs on every later
# render once the secret is present.
assert_channel_db() {
  local channel="$1" file="$2"
  local key url got want; want="$(channel_db_name "$channel")"
  for key in DATABASE_URL MIGRATE_DATABASE_URL; do
    url="$(read_var "$key" "$file")"
    [ -n "$url" ] || continue
    got="$(db_name_from_url "$url")"
    [ "$got" = "$want" ] || die "channel '$channel' env-file $file has $key pointing at database '$got', but channel '$channel' owns '$want' — refusing to render a channel file targeting another channel's database (ADR-0163 edge-DB isolation)."
  done
}

main() {
  # Optional leading --channel prod|edge (ADR-0163 S2). Additive: without it the
  # script behaves exactly as before.
  CHANNEL=""
  if [ "${1:-}" = "--channel" ]; then
    CHANNEL="${2:-}"
    [ -n "$CHANNEL" ] || die "--channel needs a value (prod|edge)"
    case "$CHANNEL" in prod|edge) ;; *) die "unknown channel: $CHANNEL (expected prod|edge)";; esac
    export CHANNEL
    shift 2
  fi

  case "${1:-}" in
    ""|emit)
      emit_canonical
      ;;
    --merge|--diff)
      local mode="$1" file="${2:-}"
      [ -n "$file" ] || die "$mode needs an env-file path"
      [ -f "$file" ] || die "env-file not found: $file"
      # Declared inputs come from the file in these modes.
      INSTALLATION_DOMAIN="$(read_var INSTALLATION_DOMAIN "$file")"
      [ -n "$INSTALLATION_DOMAIN" ] || die "INSTALLATION_DOMAIN not set in $file — cannot derive canonical config"
      local fp; fp="$(read_var PRIMARY_SLUG "$file")";  [ -n "$fp" ] && PRIMARY_SLUG="$fp"
      local fs; fs="$(read_var COLLECTIVE_SLUGS "$file")"; [ -n "$fs" ] && COLLECTIVE_SLUGS="$fs"
      export INSTALLATION_DOMAIN PRIMARY_SLUG COLLECTIVE_SLUGS
      # Channel mode: enforce the file targets its own database before rendering.
      [ -n "$CHANNEL" ] && assert_channel_db "$CHANNEL" "$file"
      CANON_TMP="$(mktemp)"
      emit_canonical >"$CANON_TMP"
      if [ "$mode" = "--merge" ]; then merge "$CANON_TMP" "$file"; else diff_report "$CANON_TMP" "$file"; fi
      ;;
    -h|--help)
      sed -n '2,30p' "$0"
      ;;
    *)
      die "unknown argument: $1 (use [--channel prod|edge] --merge FILE, --diff FILE, or no argument)"
      ;;
  esac
}

main "$@"
