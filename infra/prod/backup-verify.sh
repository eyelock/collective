#!/usr/bin/env bash
# Collective — backup-verify: automated pgBackRest scratch-restore check
# (ADR-0108, the B6 gate). Formerly named restore-drill.sh.
#
# NOT the full DR drill — that is restore-drill.sh (end-to-end restore onto a
# throwaway box, with a login proof). This is the lightweight, automatable check
# that the repo is restorable, safe to run on the LIVE box.
#
# Proves the backups are RESTORABLE, not merely present. Run it after wiring a
# new box's backups (before real partner data), and on a schedule. It:
#   1. `pgbackrest check`  — repo reachable + archiving working
#   2. `pgbackrest info`   — at least one full backup exists
#   3. restores the latest backup to a SCRATCH path (never the live data dir)
#   4. validates the restored cluster with pg_controldata
#   5. cleans up
# Everything runs inside the pgBackRest sidecar container, which already has
# pgbackrest + the repo config. The live database is never touched. Exits
# non-zero AND pages the ops SNS topic on any failure.
#
# It works out the box layout for itself: on a three-layer box (ADR-0163) the
# sidecar belongs to the collective-infra project, on a single-stack box to
# collective-prod. PGBACKREST_CONTAINER overrides the choice.
set -uo pipefail

STANZA="${PGBACKREST_STANZA:-collective}"
CTR="${PGBACKREST_CONTAINER:-}"
SCRATCH="/tmp/backup-verify"
CONF_DIR="${COLLECTIVE_CONF_DIR:-/etc/collective}"
INFRA_PG="${COLLECTIVE_INFRA_PG_CONTAINER:-collective-infra-postgres-1}"

LAYOUT=single-stack
if [ -f "$CONF_DIR/infra.env" ] \
   || grep -qx "$INFRA_PG" < <(docker ps -a --format '{{.Names}}' 2>/dev/null); then
  LAYOUT=three-layer
fi
if [ "$LAYOUT" = three-layer ]; then
  CTR="${CTR:-${COLLECTIVE_INFRA_PGBACKREST_CONTAINER:-collective-infra-pgbackrest-1}}"
  ENV_FILE="${COLLECTIVE_ENV_FILE:-$CONF_DIR/prod.env}"
else
  CTR="${CTR:-collective-prod-pgbackrest-1}"
  ENV_FILE="${COLLECTIVE_ENV_FILE:-$CONF_DIR/env}"
fi

step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; }

page() {  # best-effort SNS page; never the reason the drill "passes"
  local subject="$1"; shift
  # Same lookup as deploy.sh: the env-file first, then SSM by instance role.
  local region="${AWS_DEFAULT_REGION:-us-east-1}"
  local arn; arn=$(grep -m1 '^ALERT_TOPIC_ARN=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
  if [ -z "$arn" ] && command -v aws >/dev/null 2>&1; then
    arn=$(aws ssm get-parameter --region "$region" \
      --name "/collective/prod/ALERT_TOPIC_ARN" --query Parameter.Value --output text 2>/dev/null || true)
  fi
  if [ -n "$arn" ] && [ "$arn" != "None" ] && command -v aws >/dev/null 2>&1; then
    aws sns publish --region "$region" --topic-arn "$arn" --subject "$subject" --message "$*" >/dev/null 2>&1 || true
  fi
  printf '  ⚠ PAGE: %s — %s\n' "$subject" "$*" >&2
}

die() {
  fail "$*"
  page "Collective: restore drill FAILED" "$* — backups are NOT proven restorable. See runbooks/data/backups.md (B6). Drill on $(hostname)."
  docker exec "$CTR" sh -c "rm -rf $SCRATCH" 2>/dev/null || true
  exit 1
}

bk() { docker exec "$CTR" pgbackrest --stanza="$STANZA" "$@"; }

command -v docker >/dev/null 2>&1 || die "docker not on PATH"
state=$(docker inspect --format '{{.State.Status}}' "$CTR" 2>/dev/null || true)
if [ "$state" != running ]; then
  # bootstrap.conf is shell-sourced, so the last assignment wins.
  writes=$(grep '^COLLECTIVE_ARCHIVE_WRITE=' "$CONF_DIR/bootstrap.conf" 2>/dev/null | tail -n1 | cut -d= -f2- | tr -d "\"'" || true)
  if [ "$LAYOUT" = three-layer ] && [ "$writes" = false ]; then
    die "archive writes are off (COLLECTIVE_ARCHIVE_WRITE=false in $CONF_DIR/bootstrap.conf), so no pgbackrest sidecar runs and this box takes no backups"
  fi
  die "pgbackrest container '$CTR' is not running ($LAYOUT box, state: ${state:-no such container})"
fi

step "1/4  pgbackrest check (repo reachable + archiving)"
bk check >/dev/null 2>&1 || die "pgbackrest check failed — repo unreachable or archiving broken"
ok "check passed"

step "2/4  a full backup exists"
bk info --output=json 2>/dev/null | grep -q '"type":"full"' || die "no full backup found in the repo"
ok "at least one full backup present"

step "3/4  restore latest to scratch ($SCRATCH)"
docker exec "$CTR" sh -c "rm -rf $SCRATCH && mkdir -p $SCRATCH" || die "could not prepare scratch dir"
bk --pg1-path="$SCRATCH" --type=default restore >/dev/null 2>&1 || die "restore to scratch failed"
ok "restored"

step "4/4  validate the restored cluster"
docker exec "$CTR" pg_controldata "$SCRATCH" 2>/dev/null | grep -q 'Database cluster state' \
  || die "restored data dir failed pg_controldata validation"
ok "restored cluster is valid"

docker exec "$CTR" sh -c "rm -rf $SCRATCH" 2>/dev/null || true
step "Restore drill PASSED"
ok "backups are present, reachable, and restorable (B6 gate green)"
