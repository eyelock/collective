#!/usr/bin/env bash
# gen-secrets.sh — generate boot-trust secrets for a new Collective deployment and
# write them straight into SSM (#249, ADR-0110). Run ONCE, AFTER `tofu apply` has
# created the KMS key (alias/collective-secrets). Never run again for an existing
# deployment without --force (regenerating COLLECTIVE_ROOT_KEY permanently destroys
# all encrypted-at-rest data).
#
# Writes (SSM SecureString, encrypted under the KMS key):
#   COLLECTIVE_ROOT_KEY, COLLECTIVE_SIGNING_KEY_PEM, POSTGRES_PASSWORD,
#   KEYCLOAK_ADMIN_PASSWORD, PGBACKREST_REPO1_CIPHER_PASS, DEMO_*_PASSWORD × 6.
# Does NOT write (operator-supplied / release-owned — see secrets.auto.tfvars.example):
#   ANTHROPIC_API_KEY, GITHUB_DEPLOY_TOKEN, DESIRED_VERSION.
#
# No tfvars file is produced — secret VALUES never live on disk. Claude never sees
# these values; you run this script with your own AWS credentials.
#
# Usage:
#   ./gen-secrets.sh                 # generate + put-parameter (refuses if root key exists)
#   ./gen-secrets.sh --force         # overwrite existing params (DANGER: root key)
#   ./gen-secrets.sh --dry-run       # print what would be written (values redacted), write nothing
#   ./gen-secrets.sh --name c1       # label the escrow output (default: c0)
#   ./gen-secrets.sh --region eu-... # AWS region (default: us-east-1)
#   ./gen-secrets.sh --prefix /x     # SSM prefix (default: /collective/prod)
#   ./gen-secrets.sh --key alias/... # KMS key id/alias (default: alias/collective-secrets)
set -euo pipefail

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }
die()  { printf '\nGEN-SECRETS ABORTED: %s\n' "$*" >&2; exit 1; }

# --- argument parsing ---------------------------------------------------------
FORCE=false
DRY_RUN=false
INSTANCE_NAME="c0"
REGION="${AWS_REGION:-us-east-1}"
PREFIX="/collective/prod"
KMS_KEY="alias/collective-secrets"

while [ $# -gt 0 ]; do
  case "$1" in
    --force)   FORCE=true ;;
    --dry-run) DRY_RUN=true ;;
    --name)    shift; INSTANCE_NAME="${1:?--name requires an argument}" ;;
    --region)  shift; REGION="${1:?--region requires an argument}" ;;
    --prefix)  shift; PREFIX="${1:?--prefix requires an argument}" ;;
    --key)     shift; KMS_KEY="${1:?--key requires an argument}" ;;
    -h|--help)
      sed -n '2,30p' "$0" | sed 's/^# \{0,1\}//'
      exit 0 ;;
    *) die "unknown argument: $1" ;;
  esac
  shift
done

# --- preflight ----------------------------------------------------------------
command -v openssl >/dev/null 2>&1 || die "openssl is required but not on PATH."
command -v aws >/dev/null 2>&1     || die "aws CLI is required but not on PATH."

if ! $DRY_RUN; then
  # The KMS key must already exist (Terraform owns it now). Fail loud if not —
  # running before `tofu apply` would write unencryptable or mis-keyed params.
  aws kms describe-key --region "$REGION" --key-id "$KMS_KEY" >/dev/null 2>&1 \
    || die "KMS key '$KMS_KEY' not found in $REGION. Run 'tofu apply' first (it creates the key)."

  # Catastrophic-overwrite guard: never silently replace a live root key.
  if aws ssm get-parameter --region "$REGION" --name "$PREFIX/COLLECTIVE_ROOT_KEY" >/dev/null 2>&1; then
    if ! $FORCE; then
      printf '\n  %s\n' "WARNING: $PREFIX/COLLECTIVE_ROOT_KEY already exists in SSM."
      printf '  %s\n\n' "Regenerating it PERMANENTLY invalidates all encrypted-at-rest data. Use --force only to bootstrap a fresh box."
      die "refusing to overwrite live secrets without --force."
    fi
    printf '\n  %s\n' "--force: existing params WILL be overwritten (including the root key)."
  fi
fi

OVERWRITE=""
$FORCE && OVERWRITE="--overwrite"

# --- generate secrets ---------------------------------------------------------
step "Generating secrets for instance: $INSTANCE_NAME"

log "COLLECTIVE_ROOT_KEY          (openssl rand -hex 32)"
ROOT_KEY="$(openssl rand -hex 32)"

log "COLLECTIVE_SIGNING_KEY_PEM   (RSA 2048 via genpkey)"
SIGNING_KEY_PEM="$(openssl genpkey -algorithm RSA -pkeyopt rsa_keygen_bits:2048 2>/dev/null)"

log "POSTGRES_PASSWORD            (openssl rand -base64 32, alphanumeric)"
POSTGRES_PASSWORD="$(openssl rand -base64 32 | tr -d '+/=\n' | head -c 32)"

log "KEYCLOAK_ADMIN_PASSWORD      (openssl rand -base64 32, alphanumeric)"
KEYCLOAK_ADMIN_PASSWORD="$(openssl rand -base64 32 | tr -d '+/=\n' | head -c 32)"

log "COLLECTIVE_PROVISIONER_SECRET (openssl rand -base64 32, alphanumeric)"  # ADR-0121: gateway's realm-scoped manage-users client secret
COLLECTIVE_PROVISIONER_SECRET="$(openssl rand -base64 32 | tr -d '+/=\n' | head -c 32)"

log "PGBACKREST_REPO1_CIPHER_PASS (openssl rand -base64 48)"
CIPHER_PASS="$(openssl rand -base64 48 | tr -d '\n')"

log "DEMO_*_PASSWORD × 6          (openssl rand -base64 24, alphanumeric)"
DEMO_KAI_PASSWORD="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 20)"
DEMO_NOOR_PASSWORD="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 20)"
DEMO_SAM_PASSWORD="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 20)"
DEMO_PRIYA_PASSWORD="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 20)"
DEMO_MARCUS_PASSWORD="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 20)"
DEMO_JO_PASSWORD="$(openssl rand -base64 24 | tr -d '+/=\n' | head -c 20)"

# --- write to SSM (SecureString under the KMS key) ----------------------------
# put_secret NAME VALUE — one SecureString param, encrypted under $KMS_KEY.
put_secret() {
  local name="$1" value="$2"
  if $DRY_RUN; then
    printf '  aws ssm put-parameter --region %s --name %s/%s --type SecureString --key-id %s --value <REDACTED len=%s> %s\n' \
      "$REGION" "$PREFIX" "$name" "$KMS_KEY" "${#value}" "$OVERWRITE"
    return
  fi
  aws ssm put-parameter --region "$REGION" --name "$PREFIX/$name" \
    --type SecureString --key-id "$KMS_KEY" --value "$value" $OVERWRITE >/dev/null
  log "wrote $PREFIX/$name"
}

if $DRY_RUN; then
  step "DRY RUN — would write these SSM params (no values shown, nothing written)"
else
  step "Writing SSM params to $PREFIX (region $REGION, key $KMS_KEY)"
fi

put_secret COLLECTIVE_ROOT_KEY          "$ROOT_KEY"
put_secret COLLECTIVE_SIGNING_KEY_PEM   "$SIGNING_KEY_PEM"
put_secret POSTGRES_PASSWORD            "$POSTGRES_PASSWORD"
put_secret KEYCLOAK_ADMIN_PASSWORD      "$KEYCLOAK_ADMIN_PASSWORD"
put_secret COLLECTIVE_PROVISIONER_SECRET "$COLLECTIVE_PROVISIONER_SECRET"
put_secret PGBACKREST_REPO1_CIPHER_PASS "$CIPHER_PASS"
put_secret DEMO_KAI_PASSWORD            "$DEMO_KAI_PASSWORD"
put_secret DEMO_NOOR_PASSWORD           "$DEMO_NOOR_PASSWORD"
put_secret DEMO_SAM_PASSWORD            "$DEMO_SAM_PASSWORD"
put_secret DEMO_PRIYA_PASSWORD          "$DEMO_PRIYA_PASSWORD"
put_secret DEMO_MARCUS_PASSWORD         "$DEMO_MARCUS_PASSWORD"
put_secret DEMO_JO_PASSWORD             "$DEMO_JO_PASSWORD"

if $DRY_RUN; then
  step "DRY RUN complete — nothing written"
  exit 0
fi

# --- escrow reminder ----------------------------------------------------------
printf '\n'
printf '==> ESCROW THESE SECRETS BEFORE CONTINUING\n'
printf '  COLLECTIVE_ROOT_KEY: %s...  (64 hex chars — NEVER regenerate this)\n' "${ROOT_KEY:0:8}"
printf '  POSTGRES_PASSWORD / KEYCLOAK_ADMIN_PASSWORD / COLLECTIVE_SIGNING_KEY_PEM: in SSM\n'
printf '  PGBACKREST_REPO1_CIPHER_PASS: %s\n' "$CIPHER_PASS"
printf '    ^ Also in SSM (the box reads it from there). Escrow it: without it the\n'
printf '      entire pgBackRest archive is permanently unreadable.\n'
printf '\n'
printf '  c0 demo persona passwords (all in SSM — needed for seed-c0.sh / demo login):\n'
printf '    kai:    %s\n' "$DEMO_KAI_PASSWORD"
printf '    noor:   %s\n' "$DEMO_NOOR_PASSWORD"
printf '    sam:    %s\n' "$DEMO_SAM_PASSWORD"
printf '    priya:  %s\n' "$DEMO_PRIYA_PASSWORD"
printf '    marcus: %s\n' "$DEMO_MARCUS_PASSWORD"
printf '    jo:     %s\n' "$DEMO_JO_PASSWORD"
printf '\n'
printf '  Operator-supplied secrets are NOT generated here — set them with\n'
printf '  put-parameter (see secrets.auto.tfvars.example): ANTHROPIC_API_KEY,\n'
printf '  GITHUB_DEPLOY_TOKEN; DESIRED_VERSION is owned by the release process.\n'
printf '\n'
printf 'Store ALL of the above in a password manager. The box picks them up on its\n'
printf 'next deploy (fetch-secrets.sh reads the whole %s prefix).\n' "$PREFIX"
printf '\n'
