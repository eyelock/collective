<!-- audience: operator -->
# DR restore drill — proving a real restore (ADR-0108, the B6 gate)

How to run the demonstrated restore drill: restore a real database from the
production pgBackRest/S3 repo onto a throwaway box, bring the stack up against
it, and capture a receipt proving the data — and Keycloak member logins — came
back. This is the other half of ADR-0108: backups being *taken* is proven by
`pgbackrest check` in every deploy's verify gate; this runbook proves they are
*restorable*.

**Gates:** no real Partner's data goes on an installation until this drill has
been run against that installation's own repo, at least once, with a filed
receipt (see the template at the bottom). Re-run on a schedule (recommended:
quarterly, and after any change to the backup/restore tooling or the Postgres
major version).

## What the drill drills: the three-layer box (ADR-0163)

The box runs three compose projects, not one stack: shared **infra** (Postgres +
pgBackRest, Keycloak, Caddy, scanner), a **prod** channel and an **edge**
channel, each channel with its own database (`collective_prod`,
`collective_edge`) and Keycloak in its own `keycloak` database. `restore-drill.sh`
therefore hands over to `infra/prod/two-channel-drill.sh`, which:

1. restores the real pgBackRest repo into the infra Postgres (`restore.sh`),
2. runs `restore-transform.sh` (`collective` → `collective_prod`, Keycloak extracted
   to its own database, `collective_edge` seeded fresh — edge is reseedable and
   outside restore scope, ADR-0163 §5),
3. brings up infra Keycloak **without a realm import** and Caddy, so a restore that
   lost the `keycloak` database is a visible login failure, not a false pass,
4. deploys both channels with `deploy.sh --channel prod|edge`,
5. proves a real member login on **each** channel, through Caddy, and an
   authenticated call that the channel's gateway validates; a missing login
   credential is a **failure**, never a skip,
6. tears the box down, always, and writes a receipt.

```bash
./infra/prod/restore-drill.sh --local          # local proof, no AWS (needs `make images`)
./infra/prod/restore-drill.sh --local --negative   # also prove the false-pass guard fires
./infra/prod/restore-drill.sh <prod-tag>       # throwaway box; EDGE_TAG=<-rc tag>, LOGIN_*_PROD for a real member
```

`--keep` and `--from-tree` behave as before; `--from-tree` sets `FROM_TREE=1`.
The local mode models the physical restore (it builds a representative old-shape
database) and so proves the drill's *logic*, not the S3 restore itself; only the
throwaway-box run restores the real repo. **Never run the box mode against
production yourself as a shortcut: it is an operator's run, with AWS credentials,
on a throwaway box.**

The numbered steps and the fidelity table below describe the **retired
single-stack drill**, now `restore-drill.sh --legacy-single-stack`. They are kept
for drilling a pre-cutover release tag and as a manual walk-through of the
mechanics; they do **not** describe the live box's shape. The three-layer drill's
own parameters are in the header of `infra/prod/two-channel-drill.sh`, and its
cutover use is in `docs/runbooks/change/cutover-to-three-layer.md`. It is not in
any CI workflow: it needs images, Docker and (for the box mode) AWS.

## Two drills — don't confuse them

| | `backup-verify.sh` | `restore-drill.sh` (this runbook, one command) |
|---|---|---|
| Runs | Automated, on the live box, on a schedule | By an operator, on a throwaway box — `DEPLOY_HOST=<ip> ./infra/prod/restore-drill.sh <tag>` |
| Restores to | A scratch path inside the pgbackrest sidecar | The full postgres data volume, on a fresh box |
| Proves | The repo is reachable and `pgbackrest restore` + `pg_controldata` succeed | The **whole stack** comes back: schema, row counts, and a real Keycloak login |
| Touches the live box | No — restores to `/tmp` inside the sidecar, never the live data dir | No — runs on a **separate, throwaway** box |
| Gate it satisfies | The automated half of B6 (already wired, see `docs/runbooks/data/backups.md`) | **This is the B6 exit gate** (#312) — the end-to-end proof with a human-readable receipt |

Both read the same S3 repo. Neither ever writes to the box actually serving
Partners.

## Fidelity — what a green drill does and does NOT prove

The drill runs the **real** `compose.yml` (every service, the release images,
the real `deploy.sh` and `restore.sh`, the DB restore, Keycloak-on-Postgres) and
differs from a real recovery only by its overlay: `compose.drill.yml` stands in
for prod's `compose.realm-prod.yml` + `compose.data-volume.yml`. Track that delta
deliberately — it is exactly the set of things a green drill does **not** cover.

| Aspect | Prod (realm-prod + data-volume) | Drill (`compose.drill.yml`) | Proven by the drill? |
|---|---|---|---|
| Services / images / `deploy.sh` / `restore.sh` | real | real (same) | **Yes** |
| S3 repo → DB restore → WAL replay → promote → row counts | real | real (same) | **Yes** |
| Keycloak realms + users (they ride the `keycloak` Postgres schema, ADR-0123) | restored + re-imported | restored (import dir empty) | **Yes** — realms come back with `postgres-data` |
| A real member logs in end-to-end (Keycloak → gateway → concierge) | — | proven via the login step | **Yes** |
| **Durable data volume** | **external EBS** + `ensure-data-volumes.sh` | local docker volumes | **No** — the EBS attach path is untested |
| **Public serving** | Caddy → :80/:443, real domain + ACME TLS | Caddy **disabled** (`profiles`); services on box **loopback only** | **No** — TLS / domain / Caddy routing untested. Caddy needs a real domain + cert, so on a throwaway box it crash-loops; it is parked in the `disabled-in-drill` profile (not started, not health-gated), same as the scanner. A real recovery on a durable box with a domain runs it via `compose.realm-prod.yml`. |
| security-scanner sidecar | runs | disabled (`profiles`) | **No** — not part of data/identity recovery |
| **Restore *from* the backup repo** (S3 → DB) | real | real (same) | **Yes** — this is the core of the drill |
| **Re-archiving *to* the repo after restore** | restored cluster resumes archiving | pgbackrest has a **read-only** repo role (never writes throwaway WAL into the prod chain), so it cannot archive and never reports healthy — `restore.sh` skips the post-restore archive check, `deploy.sh` pages non-fatally, and the drill excludes it from the health gate | **No** — that the recovered box *resumes backups* is untested by design; verify separately on a real recovery box |
| Secrets + signing key | real, from SSM | throwaway (drill-grade) | **No** — recovery of the real secret material is untested |

**In one line:** a green drill proves *the data and member identities restore and
are usable through the real app*; it does **not** prove the durable-EBS attach,
public TLS serving, the scanner, or real-secret wiring. Of those, the
**external-EBS attach** is the one arguably in scope for a full disaster-recovery rehearsal
(it is part of "get the data onto a durable box") and is a candidate to fold into
the drill; the rest are box-provisioning concerns proven elsewhere.

## Prerequisites

- An operator with:
  - SSH access to provision a **throwaway** box (any of: a spare EC2 instance,
    a fresh Hetzner box via `infra/terraform/drill.sh`, or a local Docker host
    if you only need to validate the mechanics — which does not prove a real restore).
  - Read access to the production pgBackRest S3 repo (the box's instance role,
    or an operator IAM identity scoped the same way — `docs/runbooks/data/backups.md`
    "The model").
  - The pgBackRest cipher passphrase (`PGBACKREST_REPO1_CIPHER_PASS` in SSM) —
    without it the restored archive is unreadable.
  - The `collective-postgres` image at the tag currently deployed (it carries
    `pgbackrest` + its config): `ghcr.io/eyelock/collective-postgres:<tag>`.
- This is a **restore of real data to a non-prod box**. Treat the throwaway box
  as if it holds real Partner data for the duration of the drill (network
  access locked to loopback/your IP, destroyed at the end) — because it does.

## 1. Stand up the throwaway box

Any Docker host with compose v2 works. If you don't have one:

```bash
# from the repo root, on your workstation
export AWS_DEFAULT_REGION=us-east-1     # if your CLI has no default region
export DRILL_INSTANCE=t3a.large         # NOT the t3.micro default — the full
                                        # restored stack (postgres + keycloak +
                                        # 6 Go services + concierge + scanner)
                                        # needs a prod-sized box, matching prod
./infra/terraform/drill.sh aws --keep
```

`drill.sh` runs `tofu init` for you and isolates the drill in its own OpenTofu
workspace, so its box resources are named `collective-drill-*` and never collide
with a live prod box in the same account (the archive bucket it reads stays
`collective-archive-*`). Nothing else to export — in particular do **not** set
`TF_VAR_name`, which would also redirect the archive-bucket lookup.

This applies the provider module (a `t3a.large` per the export above), waits for
cloud-init, and prints a handoff block with the box's IP and the `scp`/`ssh`
commands for the next step. `--keep` leaves it up after proving `docker compose version` so you
can continue below — remember it bills until you tear it down (drill.sh
prints the exact `--destroy-only` command to do that).

## 2. Ship the drill artifacts to the box

```bash
export DEPLOY_HOST=<box-ip>          # from step 1's handoff
export DEPLOY_USER=deploy
export SSH_KEY=~/.ssh/collective_deploy

ssh -i "$SSH_KEY" "$DEPLOY_USER@$DEPLOY_HOST" 'sudo mkdir -p /opt/collective/keycloak && sudo chown -R $USER /opt/collective'

scp -i "$SSH_KEY" infra/prod/compose.yml            "$DEPLOY_USER@$DEPLOY_HOST:/opt/collective/compose.yml"
scp -i "$SSH_KEY" infra/prod/compose.drill.yml       "$DEPLOY_USER@$DEPLOY_HOST:/opt/collective/compose.drill.yml"
scp -i "$SSH_KEY" infra/prod/deploy.sh               "$DEPLOY_USER@$DEPLOY_HOST:/opt/collective/deploy.sh"
scp -i "$SSH_KEY" infra/prod/restore.sh              "$DEPLOY_USER@$DEPLOY_HOST:/opt/collective/restore.sh"
scp -i "$SSH_KEY" infra/prod/ensure-data-volumes.sh  "$DEPLOY_USER@$DEPLOY_HOST:/opt/collective/ensure-data-volumes.sh"
scp -i "$SSH_KEY" -r infra/prod/keycloak/.           "$DEPLOY_USER@$DEPLOY_HOST:/opt/collective/keycloak/"
```

`compose.drill.yml` mounts `../keycloak` relative to itself — i.e.
`/opt/collective/keycloak` next to the compose files — the same realm-c0/c1
JSON the dev stack and the acceptance overlay already use, so a login can be
proven even if the restored archive somehow predates a realm (belt-and-
suspenders; a real restore's `postgres-data` already carries the real realms).

## 3. Place secrets on the box (never through git, never through cloud-init)

```bash
ssh -i "$SSH_KEY" "$DEPLOY_USER@$DEPLOY_HOST"
```

On the box:

```bash
sudo mkdir -p /etc/collective
sudo cp /opt/collective/env.drill.example /etc/collective/env   # if you shipped it; else create it
sudo chmod 600 /etc/collective/env
sudo $EDITOR /etc/collective/env
# fill in: POSTGRES_PASSWORD, KEYCLOAK_ADMIN_PASSWORD, PGBACKREST_REPO1_S3_BUCKET,
#          PGBACKREST_REPO1_S3_KEY / _S3_KEY_SECRET (or rely on instance role —
#          see below), PGBACKREST_REPO1_CIPHER_PASS. Leave COLLECTIVE_ROOT_KEY
#          as the drill-grade zero key UNLESS the archive being restored used a
#          real root key — if so, that real key must go here too (root key and
#          archive must match or encrypted-at-rest values are unreadable).

sudo cp <path-to-signing.pem> /etc/collective/signing.pem   # gateway/notifier need it (ADR-0071)
sudo chmod 600 /etc/collective/signing.pem
```

**S3 auth is the drill box's own read-only instance role** — `drill.sh` applies
with `enable_archive_read=true`, which attaches a minimal role (GetObject +
prefix-scoped ListBucket on the archive repo, nothing else). pgBackRest reads
temporary creds from IMDS exactly like prod (`PGBACKREST_REPO1_S3_KEY_TYPE=auto`,
already set in `env.drill.example`), so **you place no static S3 keys** — just fill
`PGBACKREST_REPO1_S3_BUCKET` (`collective-archive-<account-id>`) and
`PGBACKREST_REPO1_CIPHER_PASS` (from SSM). Sanity-check the repo is reachable:
`aws s3 ls s3://collective-archive-<account-id>/pgbackrest/`.

## 4. Run the restore — against the REAL repo

```bash
export COLLECTIVE_SIGNING_KEY_PEM="$(cat /etc/collective/signing.pem)"
export COLLECTIVE_COMPOSE_OVERLAY=/opt/collective/compose.drill.yml
export COLLECTIVE_PROD_DIR=/opt/collective
export COLLECTIVE_ENV_FILE=/etc/collective/env
export RESTORE_SKIP_ARCHIVE_CHECK=1   # drill only: the box must not write to the repository

cd /opt/collective
sudo -E ./restore.sh <tag>          # <tag> = the release currently deployed to prod
```

Type `restore` at the confirmation prompt. `restore.sh`:

1. fetches `pgbackrest info` (proves the repo, credentials, and cipher pass
   are all correct — the first real proof point),
2. stops any stack already running on the box,
3. restores the latest backup set into the `postgres-data` volume,
4. starts postgres, replays WAL, promotes,
5. runs the verification queries (schema version, `partners`/`interactions`
   counts, latest interaction timestamp) — **this output is the first half of
   your receipt**, copy it verbatim,
6. skips the post-restore `pgbackrest check` in a drill (`RESTORE_SKIP_ARCHIVE_CHECK=1`): the drill
   box has read-only access to the repository and must not write to it. A real restore runs the check.

For a point-in-time restore instead of "latest", add
`--time "2026-06-07 14:00:00+00"`.

## 5. Bring up the full stack and prove the Keycloak login

```bash
sudo ./deploy.sh <tag>
```

`deploy.sh` re-runs the same backup-gate probe, brings up every service, and
(because `compose.drill.yml` pins `archive_mode=on`) leaves the pgbackrest
sidecar in its normal — not degraded — path.

Then, from the box (or over an SSH tunnel to `127.0.0.1:8080`/`:7200`, since
the drill overlay publishes those on loopback only):

```bash
# Prove a token mints against a REAL realm carried in the restored postgres-data.
# Use a real collective's realm slug + a real member's username if you know one
# from the source box; otherwise c0/kai (dev realm, always importable) proves
# the mechanism end-to-end.
curl -s -X POST http://localhost:8080/auth/realms/c0/protocol/openid-connect/token \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  -d 'grant_type=password&client_id=collective-platform&username=kai&password=dev' \
  | python3 -m json.tool
# → a non-empty access_token proves: Keycloak's `keycloak` Postgres schema
#   (ADR-0123) survived the restore, and the realm's user store is intact.

# Prove the platform accepts that token end to end.
TOKEN=$(curl -s -X POST http://localhost:8080/auth/realms/c0/protocol/openid-connect/token \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  -d 'grant_type=password&client_id=collective-platform&username=kai&password=dev' \
  | python3 -c "import json,sys;print(json.load(sys.stdin)['access_token'])")
curl -s -H "Authorization: Bearer $TOKEN" http://localhost:7200/v1/concierge/discover | python3 -m json.tool
# → 200 + a discovery list proves gateway/concierge validate the restored
#   Keycloak's JWKS and the restored Postgres RBAC tables together.
```

If you are restoring an installation's *actual* collective (not just proving
the mechanism on the dev realm), repeat the token step with a real realm slug
and a real member's credentials, and record that as the login-proof row on the
receipt instead of (or in addition to) `c0`/`kai`.

## 6. Capture the receipt

Fill in the template below from this run's output and file it (attach to the
issue/PR that tracks this drill, or commit it under
`docs/runbooks/data/receipts/` if you want a durable trail — this repo does not
currently prescribe one, file it with whatever you already use for audit
trails). See the template at the end of this file.

## 7. Tear down

```bash
# on your workstation
./infra/terraform/drill.sh aws --destroy-only

# Belt-and-suspenders: confirm the drill box is really gone (drill.sh's own
# verify checks the collective-drill-box tag; run this too):
aws ec2 describe-instances --region us-east-1 \
  --filters "Name=tag:Name,Values=collective-drill-box" \
            "Name=instance-state-name,Values=pending,running,stopping,stopped" \
  --query 'Reservations[].Instances[].InstanceId' --output text
# → empty output = no residue. Any id = terminate it by hand immediately.
```

Verifies zero residue (no lingering EC2 instance). The S3 backup bucket itself
is never touched by the drill (`restore.sh` only reads it).

If you stood the box up by hand instead, terminate it and confirm no
`postgres-data`/`pgbackrest-repo` EBS volumes are left behind (those hold
restored real data).

---

## Receipt template

Copy this block, fill it in from the drill run's actual output, and file it.

```markdown
## Restore drill receipt

- **Date run:**
- **Operator:**
- **Source repo:** s3://<bucket>/<prefix>  (installation: <c0 / c1 / prod / …>)
- **Backup restored:** <pgbackrest backup label, e.g. 20260701-033000F>
- **Restore mode:** [ ] latest   [ ] point-in-time → target: <timestamp+tz>
- **Image tag used:** <collective-postgres tag>
- **Throwaway box:** <provider + instance id/IP, destroyed at: <timestamp>>

### Row counts (from restore.sh's verify step — paste verbatim)

| Table | Count / value |
|---|---|
| schema version (goose_db_version) | |
| partners | |
| interactions | |
| latest interaction (data as of) | |

### Additional table counts (recommended — run these against the restored DB if not covered above)

| Table | Count |
|---|---|
| collectives | |
| agents | |
| workspaces | |
| usage_aggregates | |
| notifications | |
| keycloak.user_entity (per realm, if checked directly) | |

### Post-restore archiving check

- [ ] `pgbackrest check` from the restored, promoted cluster: PASS / FAIL
  (proves the PITR window continues from the new timeline)

### Keycloak / login proof

- **Realm used:** <c0 / real installation realm slug>
- **Username:** <kai (dev) / real member username>
- **Token mint:** PASS / FAIL — `access_token` returned: yes/no
- **End-to-end call proof:** <e.g. GET /v1/concierge/discover via concierge> → HTTP <code>

### Verdict

- [ ] Restore completed without manual intervention beyond the documented steps
- [ ] All row counts are non-zero and consistent with the source installation's
      known scale
- [ ] Keycloak login proof passed
- [ ] Post-restore archiving check passed
- [ ] Throwaway box destroyed, teardown verified (zero residue)

**Gate status:** <GREEN — B6 satisfied for this installation / RED — see notes>

**Notes / anomalies:**
```

---

See also: [backups.md](backups.md) (how backups are configured and confirmed
day to day) and [Incident: disk full](../incident/disk-full.md) (the failure
mode backups exist to close out).
