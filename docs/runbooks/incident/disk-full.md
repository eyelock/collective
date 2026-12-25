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

Set the names for your box first
([which box](service-down.md#first--which-box-and-which-channel)):

```bash
# single-stack box
infra=collective-prod db=collective
# three-layer box (instead of the line above)
infra=collective-infra db=collective_prod
```

A three-layer box has one Postgres server for both channels and Keycloak, so a
full disk takes all of them down and there is no channel to pick. `db` is only
the database `psql` connects to; what these steps read and change is server-wide.

## 1. Triage — is it WAL?

```bash
df -h /                                                            # 100%?
docker system df -v | sed -n '/VOLUME NAME/,$p'                    # which volume is huge?
sudo du -xhd1 /var/lib/docker/volumes/${infra}_postgres-data/_data | sort -rh | head
#   pg_wal ≈ the whole thing, base ≈ tiny  => WAL hoarding (this runbook)
```

A box with a separate data volume keeps Postgres there, not on the root disk. The
disk alarm watches both, and its message says which one crossed 80% (`root disk`
or `data volume`). Check the data volume too:

```bash
df -h /mnt/collective-data
sudo du -xhd1 /mnt/collective-data/postgres-data | sort -rh | head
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

If it is the data volume that is full, modify that volume instead. Its filesystem
has no partition, so there is no `growpart`:

```bash
sudo resize2fs "$(findmnt -no SOURCE /mnt/collective-data)" && df -h /mnt/collective-data
```

## 3. Bring Postgres back

```bash
docker start "$infra-postgres-1"
docker ps --format '{{.Names}}\t{{.Status}}' | grep -E 'postgres|gateway|registry|web'   # should go healthy
```

## 4. Stop the hoarding (drain the WAL)

Confirm the cause, then drain. **Never `rm` files in `pg_wal` by hand** —
deleting WAL Postgres still needs corrupts the database.

```bash
# pgbackrest refuses to run as root, hence -u postgres
# why is archiving failing? (usually: stanza never created / repo not configured)
docker exec -u postgres "$infra-postgres-1" pgbackrest --stanza=collective info
docker exec "$infra-postgres-1" psql -U collective -d "$db" -tAc \
  "SHOW archive_command; SHOW archive_mode; SELECT failed_count,last_failed_wal FROM pg_stat_archiver;"
```

**The right fix is to make backups work** (see [backups.md](../data/backups.md)): configure
the S3 repo, redeploy — the guardrail flips `archive_mode=on`, the sidecar creates
the stanza, archive-push starts succeeding, and Postgres recycles the backlog to
S3 on its own.

**If you must drain immediately and backups can't be wired right now**, neutralise
archiving so Postgres recycles WAL (this discards the un-shippable backlog — fine
when there is no working archive to preserve).

Single-stack box:

```bash
# archive_command is pinned on the postgres command line, so ALTER SYSTEM won't
# override it. Set COLLECTIVE_ARCHIVE_MODE=off and recreate postgres via deploy.sh
# (the ADR-0108 gate already defaults it off when the repo is unreachable):
sudo /opt/collective/deploy.sh "$(cat /opt/collective/VERSION)"
```

Three-layer box. Postgres belongs to the infra layer, so do not run `deploy.sh`
without `--channel` here: that starts the single stack beside the three layers.
The automatic updater converges the infra layer on every run, and turns archiving
back on unless `bootstrap.conf` says not to. Change that line, then converge:

```bash
sudo sed -i 's/^COLLECTIVE_ARCHIVE_WRITE=.*/COLLECTIVE_ARCHIVE_WRITE="false"/' /etc/collective/bootstrap.conf
sudo grep '^COLLECTIVE_ARCHIVE_WRITE=' /etc/collective/bootstrap.conf   # must print "false"; if nothing, add the line
sudo bash -c 'set -a; . /etc/collective/bootstrap.conf; set +a; /opt/collective/deploy-infra.sh'
```

This recreates Postgres with `archive_mode=off` and stops the pgBackRest sidecar.
No backups are taken until you set the line back to `"true"` and converge again.

Then, on either box:

```bash
docker exec "$infra-postgres-1" sh -c \
  'ls /var/lib/postgresql/data/pg_wal | grep -Ec "^[0-9A-F]{24}$"'   # watch it fall; df -h recovers
```

## 5. Verify recovery

```bash
df -h /                                                 # healthy, and FLAT over 20-30 min
df -h /mnt/collective-data                              # box with a data volume: the same
docker ps --format '{{.Names}}\t{{.Status}}' | grep -c healthy
docker exec -u postgres "$infra-postgres-1" pgbackrest --stanza=collective check   # green once backups are wired
```

## 6. Close it out

- Once backups are wired (backups.md) the disk-fill class is gone — the guardrail
  refuses to archive without a reachable repo, and the disk watch pages at 80%.
- Reconcile any hand-fixes back into IaC; don't leave a manually-edited
  env-file, `bootstrap.conf` or `VERSION` undocumented.
