<!-- audience: operator -->
# Incident — root disk full / Postgres down (WAL hoarding)

> Part of [incident response](README.md). If you're not sure the symptom is disk,
> start at the [service-down hub](service-down.md) and branch here.

Symptom: the box's root disk hits 100%, Postgres
crashes (`FATAL: the database system is in recovery mode`, or won't start), the
stack goes unhealthy, deploys won't finalize. Root cause is almost always
**pgBackRest WAL hoarding** — `archive_mode=on` with a repo that isn't actually
working, so Postgres retains every WAL segment until the disk fills.

> The ADR-0108 guardrail + disk alarm should now catch this at 80% and page
> *before* it crashes. This runbook is the recovery if it ever happens anyway.

## 1. Triage — is it WAL?

```bash
df -h /                                                            # 100%?
docker system df -v | sed -n '/VOLUME NAME/,$p'                    # which volume is huge?
sudo du -xhd1 /var/lib/docker/volumes/collective-prod_postgres-data/_data | sort -rh | head
#   pg_wal ≈ the whole thing, base ≈ tiny  => WAL hoarding (this runbook)
```

## 2. Relieve the disk (grow the EBS — non-destructive)

If the disk is so full `growpart` can't even make a temp dir, free a little first:

```bash
sudo apt-get clean; sudo journalctl --vacuum-size=20M; docker image prune -f
```

Grow the volume (from a machine with AWS creds), then grow the filesystem on the box:

```bash
aws ec2 modify-volume --region us-east-1 --volume-id <vol-id> --size <bigger>     # e.g. 80 -> 160
# wait for state "optimizing", then on the box:
sudo growpart /dev/nvme0n1 1 && sudo resize2fs /dev/nvme0n1p1 && df -h /
```

## 3. Bring Postgres back

```bash
docker start collective-prod-postgres-1
docker ps --format '{{.Names}}\t{{.Status}}' | grep -E 'postgres|gateway|registry|web'   # should go healthy
```

## 4. Stop the hoarding (drain the WAL)

Confirm the cause, then drain. **Never `rm` files in `pg_wal` by hand** —
deleting WAL Postgres still needs corrupts the database.

```bash
# why is archiving failing? (usually: stanza never created / repo not configured)
docker exec collective-prod-postgres-1 pgbackrest --stanza=collective info
docker exec collective-prod-postgres-1 psql -U collective -d collective -tAc \
  "SHOW archive_command; SHOW archive_mode; SELECT failed_count,last_failed_wal FROM pg_stat_archiver;"
```

**The right fix is to make backups work** (see [backups.md](../data/backups.md)): configure
the S3 repo, redeploy — the guardrail flips `archive_mode=on`, the sidecar creates
the stanza, archive-push starts succeeding, and Postgres recycles the backlog to
S3 on its own.

**If you must drain immediately and backups can't be wired right now**, neutralise
archiving so Postgres recycles WAL (this discards the un-shippable backlog — fine
when there is no working archive to preserve):

```bash
# archive_command is pinned on the postgres command line, so ALTER SYSTEM won't
# override it. Set COLLECTIVE_ARCHIVE_MODE=off and recreate postgres via deploy.sh
# (the ADR-0108 gate already defaults it off when the repo is unreachable):
sudo /opt/collective/deploy.sh "$(cat /opt/collective/VERSION)"
docker exec collective-prod-postgres-1 sh -c \
  'ls /var/lib/postgresql/data/pg_wal | grep -Ec "^[0-9A-F]{24}$"'   # watch it fall; df -h / recovers
```

## 5. Verify recovery

```bash
df -h /                                                 # healthy, and FLAT over 20-30 min
docker ps --format '{{.Names}}\t{{.Status}}' | grep -c healthy
docker exec collective-prod-postgres-1 pgbackrest --stanza=collective check   # green once backups are wired
```

## 6. Close it out

- Once backups are wired (backups.md) the disk-fill class is gone — the guardrail
  refuses to archive without a reachable repo, and the disk watch pages at 80%.
- Reconcile any hand-fixes back into IaC; don't leave a manually-edited
  `/etc/collective/env` or a hand-written `VERSION` undocumented.
