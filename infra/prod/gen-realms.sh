#!/usr/bin/env bash
# gen-realms.sh — generate per-collective Keycloak realm JSON files from the template.
# Run before the first-boot realm import (compose.realm-prod.yml). Requires envsubst.
#
# Reads:  infra/prod/keycloak/realm-template-prod.json
# Writes: infra/prod/keycloak/import/realm-${slug}.json  (one per slug; gitignored)
#
# Output goes to a dedicated import/ subdir because Keycloak imports EVERY
# *.json in the mounted dir — mounting the template alongside the generated
# files crashes the server ("Character '$' not allowed" on ${KC_REALM_NAME}).
#
# Usage:
#   INSTALLATION_DOMAIN=collectives.example.com ./gen-realms.sh
#   INSTALLATION_DOMAIN=collectives.example.com COLLECTIVE_SLUGS="c0 c1 c2" ./gen-realms.sh
#   INSTALLATION_DOMAIN=collectives.example.com ./gen-realms.sh --dry-run
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
KC_DIR="$SCRIPT_DIR/keycloak"
IMPORT_DIR="$KC_DIR/import"
TEMPLATE="$KC_DIR/realm-template-prod.json"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nGEN-REALMS ABORTED: %s\n' "$*" >&2; exit 1; }

# --- argument parsing ---------------------------------------------------------
DRY_RUN=false

while [ $# -gt 0 ]; do
  case "$1" in
    --dry-run) DRY_RUN=true ;;
    -h|--help)
      cat <<'EOF'
Usage:
  INSTALLATION_DOMAIN=<domain> gen-realms.sh
  INSTALLATION_DOMAIN=<domain> COLLECTIVE_SLUGS="c0 c1" gen-realms.sh
  INSTALLATION_DOMAIN=<domain> gen-realms.sh --dry-run    print what would be generated, write nothing
EOF
      exit 0 ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done

# --- preflight ----------------------------------------------------------------
command -v envsubst >/dev/null 2>&1 || die "envsubst is required but not on PATH (install gettext)."

: "${INSTALLATION_DOMAIN:?INSTALLATION_DOMAIN is required (e.g. collectives.eyelock.net)}"
COLLECTIVE_SLUGS="${COLLECTIVE_SLUGS:-c0 c1}"

[ -f "$TEMPLATE" ] || die "template not found: $TEMPLATE"

# --- generate -----------------------------------------------------------------
step "Generating realm files for: $COLLECTIVE_SLUGS  (domain: $INSTALLATION_DOMAIN)"

$DRY_RUN || mkdir -p "$IMPORT_DIR"

for slug in $COLLECTIVE_SLUGS; do
  OUT="$IMPORT_DIR/realm-${slug}.json"
  export KC_REALM_NAME="$slug"
  export KC_PARTNER_REDIRECT_URIS="https://${slug}.${INSTALLATION_DOMAIN}/*"
  export KC_PARTNER_WEB_ORIGINS="https://${slug}.${INSTALLATION_DOMAIN}"

  # c0 gets the six demo personas; all other realms get an empty users array.
  # Passwords come from DEMO_*_PASSWORD env vars (populated by autoupdate.sh
  # from /etc/collective/env, which fetch-secrets.sh fills from SSM).
  if [ "$slug" = "c0" ]; then
    C0_USERS_TMPL="$KC_DIR/c0-users.json.tmpl"
    if [ -z "${DEMO_KAI_PASSWORD:-}" ]; then
      log "WARNING: DEMO_*_PASSWORD not set — c0 realm will import with no demo users"
      export KC_DEMO_USERS='[]'
    elif [ ! -f "$C0_USERS_TMPL" ]; then
      log "WARNING: $C0_USERS_TMPL not found — c0 realm will import with no demo users"
      export KC_DEMO_USERS='[]'
    else
      KC_DEMO_USERS="$(envsubst '$KC_REALM_NAME $DEMO_KAI_PASSWORD $DEMO_NOOR_PASSWORD $DEMO_SAM_PASSWORD $DEMO_PRIYA_PASSWORD $DEMO_MARCUS_PASSWORD $DEMO_JO_PASSWORD' < "$C0_USERS_TMPL")"
      export KC_DEMO_USERS
    fi
  else
    export KC_DEMO_USERS='[]'
  fi

  if $DRY_RUN; then
    log "DRY RUN: would write $OUT"
    log "  KC_REALM_NAME=$KC_REALM_NAME"
    log "  KC_PARTNER_REDIRECT_URIS=$KC_PARTNER_REDIRECT_URIS"
    log "  KC_PARTNER_WEB_ORIGINS=$KC_PARTNER_WEB_ORIGINS"
    if [ "$slug" = "c0" ] && [ -n "${DEMO_KAI_PASSWORD:-}" ]; then
      log "  KC_DEMO_USERS=<6 demo personas — passwords set>"
    else
      log "  KC_DEMO_USERS=[]"
    fi
  else
    envsubst < "$TEMPLATE" > "$OUT"
    log "wrote $OUT"
    log "  KC_REALM_NAME=$KC_REALM_NAME"
    log "  KC_PARTNER_REDIRECT_URIS=$KC_PARTNER_REDIRECT_URIS"
    log "  KC_PARTNER_WEB_ORIGINS=$KC_PARTNER_WEB_ORIGINS"
    if [ "$slug" = "c0" ] && [ -n "${DEMO_KAI_PASSWORD:-}" ]; then
      log "  demo users: kai noor sam priya marcus jo (passwords from SSM)"
    else
      log "  demo users: none"
    fi
  fi
done

if $DRY_RUN; then
  step "DRY RUN complete — no files written"
else
  step "Done — Keycloak will import all realm-*.json on next first-boot run"
  printf '\n'
  printf '  Mount %s as /opt/keycloak/data/import (compose.realm-prod.yml does this).\n' "$IMPORT_DIR"
  printf '  Keycloak imports all *.json in the dir; generated files are gitignored.\n'
  printf '\n'
fi
