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
# pgbackrest + the repo config from /etc/collective/env. The live database is
# never touched. Exits non-zero AND pages the ops SNS topic on any failure.
set -uo pipefail

STANZA="${PGBACKREST_STANZA:-collective}"
CTR="${PGBACKREST_CONTAINER:-collective-prod-pgbackrest-1}"
SCRATCH="/tmp/backup-verify"
ENV_FILE="${COLLECTIVE_ENV_FILE:-/etc/collective/env}"

step() { printf '\n==> %s\n' "$*"; }
ok()   { printf '  OK   %s\n' "$*"; }
fail() { printf '  FAIL %s\n' "$*" >&2; }

page() {  # best-effort SNS page; never the reason the drill "passes"
  local subject="$1"; shift
  local arn; arn=$(grep -m1 '^COLLECTIVE_ALERT_TOPIC_ARN=' "$ENV_FILE" 2>/dev/null | cut -d= -f2- || true)
  if [ -n "$arn" ] && command -v aws >/dev/null 2>&1; then
    aws sns publish --topic-arn "$arn" --subject "$subject" --message "$*" >/dev/null 2>&1 || true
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
docker ps --format '{{.Names}}' | grep -qx "$CTR" || die "pgbackrest container '$CTR' is not running"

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
