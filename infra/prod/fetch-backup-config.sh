#!/usr/bin/env bash
# Collective — pgBackRest repo-config delivery shim (ADR-0108).
#
# The pgBackRest repo config (the PGBACKREST_REPO1_* params) and the cipher pass
# live in SSM, written by Terraform (backups.tf). A box that fetches its whole
# env from SSM (SECRET_SOURCE=ssm) already receives them — but a FILE-mode box
# gets only what cloud-init's bootstrap-minimum env carries: secrets + declared
# inputs, NOT the backup config. So deploy.sh's backup gate, which reads
# PGBACKREST_REPO1_* from the env-file, finds nothing and leaves archiving OFF
# (the same delivery gap as the DEMO_* miss, #260).
#
# This shim closes that gap: it reads the repo config + cipher from SSM via the
# box's IAM instance role and merges them into the env-file BEFORE the gate, on
# EVERY deploy (#241 self-heal) — so turning backups on never needs a box
# replace, only a redeploy. It is a no-op (exit 0) off-box: no `aws` on PATH, or
# no params in SSM (a no-backup installation), is normal, not an error.
#
# Env knobs:
#   ENV_FILE     env-file to merge into   (default: /etc/collective/env)
#   SSM_PREFIX   SSM path prefix          (default: /collective/prod)
#   AWS_REGION / AWS_DEFAULT_REGION       (default: us-east-1)
set -euo pipefail

ENV_FILE="${ENV_FILE:-/etc/collective/env}"
SSM_PREFIX="${SSM_PREFIX:-/collective/prod}"
REGION="${AWS_REGION:-${AWS_DEFAULT_REGION:-us-east-1}}"

# The repo config (non-secret) + the one secret (cipher pass). Names match
# backups.tf and the gate's greps in deploy.sh.
BACKUP_KEYS="
PGBACKREST_REPO1_TYPE
PGBACKREST_REPO1_S3_BUCKET
PGBACKREST_REPO1_S3_REGION
PGBACKREST_REPO1_S3_ENDPOINT
PGBACKREST_REPO1_PATH
PGBACKREST_REPO1_S3_KEY_TYPE
PGBACKREST_REPO1_CIPHER_TYPE
PGBACKREST_REPO1_CIPHER_PASS
PGBACKREST_REPO1_RETENTION_FULL
"

log()  { printf '  %s\n' "$*"; }
step() { printf '\n==> %s\n' "$*"; }

# No AWS CLI → nothing to fetch (local / dev / acceptance). Not an error.
command -v aws >/dev/null 2>&1 || { log "no aws on PATH — skipping backup repo config fetch"; exit 0; }
[ -f "$ENV_FILE" ] || { log "no env-file at $ENV_FILE — skipping backup repo config fetch"; exit 0; }

# Upsert KEY=value into the env-file WITHOUT interpreting the value (the cipher
# pass is base64 and may contain + / =). Strip any existing line for the key,
# then append the fresh one — so a re-run replaces in place, never duplicates.
upsert() {
  local k="$1" v="$2" tmp
  tmp="$(mktemp)"
  grep -v "^${k}=" "$ENV_FILE" > "$tmp" 2>/dev/null || true
  printf '%s=%s\n' "$k" "$v" >> "$tmp"
  cat "$tmp" > "$ENV_FILE"
  rm -f "$tmp"
}

step "Backup repo config (SSM -> env-file)"
merged=0
for k in $BACKUP_KEYS; do
  v="$(aws ssm get-parameter --region "$REGION" --name "$SSM_PREFIX/$k" \
        --with-decryption --query Parameter.Value --output text 2>/dev/null || true)"
  [ -n "$v" ] && [ "$v" != "None" ] || continue
  upsert "$k" "$v"
  merged=$((merged + 1))
done
chmod 600 "$ENV_FILE" 2>/dev/null || true

if [ "$merged" -gt 0 ]; then
  log "merged $merged pgBackRest repo param(s) from $SSM_PREFIX into $ENV_FILE"
else
  log "no pgBackRest repo params under $SSM_PREFIX — backup gate will leave archiving off (expected on a no-backup box)"
fi
