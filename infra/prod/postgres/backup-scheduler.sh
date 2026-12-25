#!/usr/bin/env bash
# pgBackRest sidecar entrypoint (ADR-0076 B2 slice 4).
#
# Brings the stanza up, proves archiving end to end, guarantees a baseline full
# exists, then takes a scheduled full every day at BACKUP_TIME (UTC). Retention
# is enforced by pgbackrest itself (repo1-retention-full) after each backup.
#
# Health contract: /tmp/pgbackrest-ok exists while the last operation succeeded
# (the compose healthcheck tests it). A failed scheduled backup removes it and
# retries every BACKUP_RETRY_SECONDS until it succeeds. A failed bring-up
# (stanza-create/check/baseline) exits non-zero: the container restart-loops
# visibly unhealthy rather than silently running an unprotected stack.
set -u

STANZA="${PGBACKREST_STANZA:-collective}"
BACKUP_TIME="${BACKUP_TIME:-03:30}"               # daily full, UTC HH:MM
RETRY_SECONDS="${BACKUP_RETRY_SECONDS:-3600}"
OK_FILE=/tmp/pgbackrest-ok

log() { printf '%s scheduler: %s\n' "$(date -u +%FT%TZ)" "$*"; }

log "waiting for postgres on the shared socket"
# Name a role and database that exist: the defaults (the OS user) do not, and
# Postgres logs an error for every probe.
until pg_isready -q -U collective -d postgres 2>/dev/null; do sleep 2; done

# Degraded mode (ADR-0108). deploy.sh's backup gate sets COLLECTIVE_ARCHIVE_MODE=off
# (and pages) when it could not prove the S3 repo reachable; postgres then boots
# with archive_mode=off. Running stanza-create/check against an unproven repo
# would just fail and exit, restart-looping this sidecar — noise, and the kind of
# thrash that wedged the v0.5.3 deploy. Instead: idle here, unhealthy-but-quiet.
# The page already went out; PITR resumes when the repo is fixed and the next
# deploy flips archiving back on.
if [ "${COLLECTIVE_ARCHIVE_MODE:-off}" != "on" ]; then
  rm -f "$OK_FILE"
  log "DEGRADED: COLLECTIVE_ARCHIVE_MODE=${COLLECTIVE_ARCHIVE_MODE:-off} — repo not proven at deploy (already paged). Backups paused; idling. Fix the repo + redeploy to resume PITR."
  while :; do sleep 3600; done
fi

# Idempotent: creates the stanza in the repo on first boot, no-ops thereafter.
if ! pgbackrest --stanza="$STANZA" stanza-create; then
  log "stanza-create FAILED — check the repo config (PGBACKREST_* env)"
  exit 1
fi

# End-to-end archiving proof: forces a WAL switch and waits for the push.
if ! pgbackrest --stanza="$STANZA" check; then
  log "check FAILED — archive_command or repo unreachable"
  exit 1
fi

# A stack with archiving but no baseline is not restorable: take the first
# full immediately rather than waiting for tonight's slot.
if pgbackrest --stanza="$STANZA" info | grep -q 'no valid backups'; then
  log "no full backup in the repo — taking the baseline now"
  if ! pgbackrest --stanza="$STANZA" --type=full backup; then
    log "baseline backup FAILED"
    exit 1
  fi
fi

touch "$OK_FILE"
log "stanza ready — daily full at ${BACKUP_TIME} UTC"

while :; do
  now=$(date -u +%s)
  next=$(date -u -d "today ${BACKUP_TIME}" +%s)
  [ "$next" -le "$now" ] && next=$(date -u -d "tomorrow ${BACKUP_TIME}" +%s)
  log "next full in $(((next - now) / 60)) min"
  sleep $((next - now))

  until pgbackrest --stanza="$STANZA" --type=full backup; do
    rm -f "$OK_FILE"
    log "scheduled full FAILED — unhealthy; retrying in $((RETRY_SECONDS / 60)) min"
    sleep "$RETRY_SECONDS"
  done
  touch "$OK_FILE"
  log "scheduled full complete"
done
