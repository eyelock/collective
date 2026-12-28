# Backups — pgBackRest → S3 (verified)

How database backups are configured, how to confirm they actually work, and how
to prove they're restorable. Implements **ADR-0108** — *a box never runs
`archive_mode=on` without a proven repo.*

## The model

- **Engine:** pgBackRest. The Postgres container archives WAL via
  `archive_command`; the `pgbackrest` sidecar (`backup-scheduler`) creates the
  stanza, proves archiving with `pgbackrest check`, takes a baseline full, then
  a daily full with `repo1-retention-full=7` (~1 week of PITR).
- **Repo:** S3. Configurable via Terraform — shared (the `collective-archive-*`
  bucket under the `pgbackrest/` prefix, default) or a dedicated bucket
  (`var.backup_bucket`). Either way the box's IAM is scoped to `<bucket>/<prefix>*`
  only, so it can never touch the `tofu/` state in the shared bucket.
- **Auth:** the box's instance role (`repo1-s3-key-type=auto`) — no static keys.
- **Encryption:** client-side `aes-256-cbc` (cipher pass in SSM) **plus** bucket
  SSE. The cipher pass is the one backup secret — 🔴 lose it and existing backups
  are unreadable; escrow it like the root key.
- **The guardrail:** `archive_mode` is NOT hard-coded on. `deploy.sh` probes the
  S3 repo first and sets `COLLECTIVE_ARCHIVE_MODE=on` only when it's reachable;
  otherwise the app comes up with archiving **off** (no WAL hoarding, no
  disk-fill) and **pages** the ops SNS topic. So a misconfigured repo degrades
  loudly — it can never silently crash the box.

## What the disk alarm watches

Every 5 minutes `autoupdate.sh` checks the root disk and, on a box with a data
volume mounted at `/mnt/collective-data` (where Postgres, and any WAL it cannot
archive, then live), that volume too. Each pages the ops SNS topic once on
reaching 80%, and re-arms when it drops below. A page that cannot be sent is
tried again on the next check. The message says which one:
`root disk` or `data volume`. Recovery: [disk-full.md](../incident/disk-full.md).

## Provisioning a box's backups (Terraform)

1. Set `alert_email` (where the disk alarm + guardrail page). Optionally
   `backup_bucket` / `backup_prefix` for a dedicated repo.
2. `tofu plan` → review (additive: S3 policy, SNS topic + sub) → `tofu apply`.
3. Write the cipher pass straight to SSM, **never** into a tofu variable file (see
   [secrets-setup.md](/runbooks/lifecycle/secrets-setup.md#aws-setup-secret_sourcessm)), then escrow
   it. On a fresh install `infra/prod/gen-secrets.sh` already does this; do not do it twice.
   ```bash
   # No --overwrite: this must fail if a passphrase exists, because replacing it
   # makes the existing backups unreadable.
   aws ssm put-parameter --region us-east-1 \
     --name /collective/prod/PGBACKREST_REPO1_CIPHER_PASS \
     --type SecureString --key-id alias/collective-secrets \
     --value "$(openssl rand -base64 48 | tr -d '\n')"
   ```
4. Confirm the SNS email subscription from your inbox (one click).
5. The `PGBACKREST_*` config + cipher reach the box from SSM on **every deploy**,
   regardless of secret source: `deploy.sh` runs `fetch-backup-config.sh` (the box
   instance role) which merges the repo config + cipher into `/etc/collective/env`
   right before the backup gate. A `SECRET_SOURCE=ssm` box already has them from the
   full fetch; a `SECRET_SOURCE=file` box — whose cloud-init bootstrap env carries
   only secrets + declared inputs, **not** the backup config — gets them here, so a fresh box does not come up without backups. It is
   self-healing (#241): turning backups on never needs a box replace, only a
   redeploy. The gate then flips archiving on and the sidecar bootstraps the stanza.

## Confirm it's working

The backup sidecar is in a different compose project on each box layout
([service-down.md](../incident/service-down.md) says how to tell them apart). Set
the name for your box first:

```bash
infra=collective-prod    # single-stack box
infra=collective-infra   # three-layer box
```

A three-layer box with `COLLECTIVE_ARCHIVE_WRITE="false"` in
`/etc/collective/bootstrap.conf` runs no sidecar and takes no backups, so these
commands do not apply to it.

```bash
# on the box
docker exec "$infra-pgbackrest-1" pgbackrest --stanza=collective check   # OK, not "missing stanza path"
docker exec "$infra-pgbackrest-1" pgbackrest --stanza=collective info    # shows full backup(s) + WAL archive
docker ps --format '{{.Names}}\t{{.Status}}' | grep pgbackrest            # (healthy)
aws s3 ls s3://collective-archive-<acct>/pgbackrest/ --recursive | head           # objects present
```

In the app: `WAL archiving ENABLED` in the deploy log, and `pg_wal` stays small
(a few dozen segments), not climbing.

## Prove it's restorable (B6 gate)

```bash
/opt/collective/backup-verify.sh
```

The script finds the sidecar on either box layout. It checks the repo, asserts a
full backup exists, restores the latest to a **scratch** path (never the live data
dir), validates it with `pg_controldata`, cleans up, and pages on any failure.
Where no sidecar runs because archive writes are off, it says so and fails. **Run this before real partner data lands on a box, and
on a schedule.** A green drill is the difference between "we have backups" and
"we have *restorable* backups."

## If the guardrail pages "WAL archiving DISABLED"

The repo isn't configured/reachable, so the box is running **without backups**
(but is up and safe — no WAL hoard). Fix the repo:

1. Check the cipher SSM param exists (`PGBACKREST_REPO1_CIPHER_PASS`) and the box
   role has S3 on the prefix.
2. `aws s3api list-objects-v2 --bucket <bucket> --prefix <prefix>/ --max-keys 1`
   *from the box* — must exit 0 (instance role). Use this, **not** `aws s3 ls`,
   which exits 1 on an empty prefix; the gate
   probes reachability, not emptiness. Containers reach the
   instance role only with IMDSv2 hop limit ≥ 2 (`main.tf` sets it).
3. **On a single-stack box, just redeploy** (bump `DESIRED_VERSION` or re-run the deploy). `deploy.sh`'s
   `fetch-backup-config.sh` re-merges the `PGBACKREST_*` keys + cipher from SSM into
   `/etc/collective/env` on every deploy, so a box that booted without the config
   self-heals — no box replace, no hand-appending. The gate then flips archiving
   back on and the sidecar bootstraps. (If it's still off after a redeploy, the
   cause is step 1 or 2 — the params genuinely aren't in SSM, or S3 is unreachable.)
4. **On a three-layer box** the sidecar belongs to the infra layer, which a
   channel redeploy does not converge. Redeploy a channel, which re-reads SSM into
   `infra.env` as well as its own env-file, then converge the infra layer:
   ```bash
   sudo bash -c 'set -a; . /etc/collective/bootstrap.conf; set +a; /opt/collective/deploy.sh --channel prod <deployed-tag>'
   sudo bash -c 'set -a; . /etc/collective/bootstrap.conf; set +a; /opt/collective/deploy-infra.sh'
   ```
   `<deployed-tag>` is what `/opt/collective/prod.VERSION` holds.

See also: [incident-disk-full.md](../incident/disk-full.md) for the recovery if a box
ever did hoard WAL to a full disk.
