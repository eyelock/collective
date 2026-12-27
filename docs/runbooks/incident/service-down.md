<!-- audience: operator -->
# Incident — a service is down or the box is misbehaving

The triage hub. Use it when the installation is up but something's wrong and you
don't yet know which service is at fault. It gets you from a symptom to "it's
_this_ service, for _this_ reason", then hands off to a deep-dive if the fix is
involved.

**Provider-agnostic.** Every command below is `docker` / `docker compose` / `psql`
/ `curl` and works identically on the AWS box and the Hetzner box. The only two
things that differ (grow the disk, fetch a secret) are isolated in the
[appendix](#appendix-provider-specifics).

Containers are named `<project>-<svc>-1` (compose derives the name from the
project; there are no `container_name:` pins). Everything runs from
`/opt/collective`, where the compose files live.

## First — which box, and which channel

There are two box layouts. `sudo ls /etc/collective` tells them apart: a
three-layer box ([ADR-0163](/architecture/adr/0163-three-layer-box-release-channels-external-idp.md))
has `infra.env`, a single-stack box does not.

| | Single-stack box | Three-layer box |
|---|---|---|
| Postgres, Keycloak, Caddy, security scanner, pgBackRest | project `collective-prod` | project `collective-infra` |
| The application services | project `collective-prod` | one project for each channel: `collective-prod` and `collective-edge` |
| Application database | `collective` | one for each channel: `collective_prod` and `collective_edge` |
| Env-file | `/etc/collective/env` | `infra.env`, `prod.env` and `edge.env` in `/etc/collective` |
| Deployed version | `/opt/collective/VERSION` | `/opt/collective/prod.VERSION` and `edge.VERSION` |

The commands on these pages use three shell variables for the names that differ.
Set them in the shell you are working in, with the lines for your box.

Single-stack box:

```bash
infra=collective-prod app=collective-prod db=collective
```

Three-layer box:

```bash
channel=prod   # or edge
infra=collective-infra app=collective-$channel db=collective_$channel
```

On a three-layer box the host `c0.<domain>` is served by the `edge` channel and
every other host by `prod`. A check on an application service or its database is
for one channel: if both may be affected, run it once for each.

---

## Step 0 — triage in one screen

```bash
docker ps -a --filter name=collective- --format '{{.Names}}\t{{.Status}}'   # who's up / restarting / exited
df -h /                                           # disk — a common cause of outages
docker stats --no-stream                          # runaway mem / CPU
docker ps -a --filter name=collective- \
  --format '{{.Names}}\t{{.Status}}' | grep -v '(healthy)'   # just the suspects
```

The `docker ps` checks don't read a compose file, so they need no environment.
`name=collective-` covers both box layouts: the single stack, and the three-layer
box (ADR-0163) with its `collective-prod`, `collective-edge` and
`collective-infra` projects. The names in the output say which channel a suspect
belongs to.
`logger` has no healthcheck, so it is always in the suspects list: `Up` is healthy
for it.

If `df -h /` is near 100%, stop here and go to [disk-full.md](disk-full.md) — a
full root disk crashes Postgres and cascades into everything else.

## Step 1 — read the boot chain top-down

Services come up in dependency tiers. A red service is usually a *symptom of the
tier above it*, so diagnose the **highest** unhealthy link first, not the loudest
one.

```
postgres + keycloak  →  migrate (one-shot)  →  registry + gateway
   →  logger / meter / notifier  →  collective-mcp  →  concierge  →  web  →  caddy
```

The classic trap: a 502 in the browser looks like `web` is down, but `web` almost
never fails on its own — it's fanning out to gateway / registry / meter /
concierge / caddy, and one of those upstream is the real fault.

## Step 2 — per-service quick reference

For each service: is it up, where its logs are, and the common failure modes
with their fix. Generic log read is
`docker logs --tail=100 "$app-<svc>-1"` (add `-f` to follow). For postgres,
keycloak, caddy, security-scanner and pgbackrest, use `"$infra-<svc>-1"`.

| Service / port | Is it up? | Common failure → fix |
|---|---|---|
| **postgres** `:5432` | `docker exec "$infra-postgres-1" pg_isready -U collective` | Won't start after a hard kill → stale `postmaster.pid` in the data volume; remove just that file, never touch `pg_wal`. Disk 100% / `in recovery` → **WAL hoarding**, go to [disk-full.md](disk-full.md). |
| **keycloak** `:8080` | `curl -fs https://<host>/auth/realms/<realm>/.well-known/openid-configuration \| grep -q issuer` | Won't start → can't reach `KC_DB` (postgres). On a single-stack box, also check for a missing `keycloak` schema (migrate didn't run); a three-layer box gives Keycloak its own `keycloak` database, which migrate does not touch. Issuer-URL mismatch → `KC_HTTP_RELATIVE_PATH=/auth` must match `OIDC_ISSUER_URL` in the env-file (three-layer: the channel's). → [auth-login.md](auth-login.md). |
| **migrate** (one-shot) | `docker exec "$infra-postgres-1" psql -U collective -d "$db" -tAc "SELECT max(version_id) FROM goose_db_version WHERE is_applied"` (the schema version; a deploy leaves no `migrate` container) | A failed migration blocks the deploy. See [running compose by hand](#running-compose-by-hand). |
| **gateway** `:7100` | `docker ps -a --filter name="$app-gateway-" --format '{{.Names}} {{.Status}}'` | JWKS fetch fails at boot → **Caddy isn't up** (gateway pulls JWKS over the public HTTPS URL). Missing `COLLECTIVE_SIGNING_KEY_PEM` (deploy.sh exports it before `up`). Invite 503s / `configured=false` → dropped `PROVISIONER_SECRET` in the env-file (three-layer: the channel's); the value is in SSM, append it and recreate gateway. **Health OK but every chat/agent call 502s** → the platform LLM key itself may be broken (credit exhaustion, revoked key) — health checks don't catch this since the process is up. Grep for `"sustained LLM provider failure"` in gateway logs (#374); it fires once per outage after 3 consecutive billing/auth failures on the platform key, distinct from ordinary rate limits which never alert. |
| **registry** `:7101` | `docker ps -a --filter name="$app-registry-" --format '{{.Names}} {{.Status}}'` | Boots concurrently with gateway and retry-loops on the gateway JWKS — transient is fine. Persistent → multi-issuer / issuer-URL misconfig. |
| **logger** (no port) | `docker ps -a --filter name="$app-logger-" --format '{{.Names}} {{.Status}}'` (liveness = process running) | Two logger instances → duplicate `outbox_id` inserts; ensure only one. Outbox draining but downstream stale → check for dead-lettered events (`failed_at` set) + the projection-integrity sweep (ADR-0129). |
| **meter** `:7300` | `docker ps -a --filter name="$app-meter-" --format '{{.Names}} {{.Status}}'` | Usage not updating → `meter_checkpoint` stalled. The pipeline ticks every 500ms; allow a couple of seconds before concluding it's stuck. |
| **notifier** `:7400` | `docker ps -a --filter name="$app-notifier-" --format '{{.Names}} {{.Status}}'` | No notifications → `notifier_checkpoint` stalled (it's re-derivable by resetting the checkpoint). Booking notifications only → `schedule_events` rows left with `notified_at` empty. Needs the **same** signing PEM as the gateway. → [pipeline-stalled.md](pipeline-stalled.md). |
| **collective-mcp** `:7201` | `docker ps -a --filter name="$app-collective-mcp-" --format '{{.Names}} {{.Status}}'` | Concierge says "no match" / confabulates → trace the actual tool path; check multi-issuer JWT validation and seed visibility as well as ACLs. |
| **concierge** `:7200` | `docker ps -a --filter name="$app-concierge-" --format '{{.Names}} {{.Status}}'` | Answers come back blank → the `statusWriter` write-deadline path (the status writer must implement `Unwrap`). Depends on gateway + registry + collective-mcp being healthy first. |
| **web** `:7500` | `docker ps -a --filter name="$app-web-" --format '{{.Names}} {{.Status}}'` | Health OK but browser 502 → Caddy or an upstream (gateway / registry / meter / concierge) is down, not web. Confirm the deployed version via the CSS hash. |
| **caddy** `:80/:443` | `curl -sI https://<host>/` | No TLS / ACME failures → certificate issuance. **Also breaks gateway boot** (gateway fetches JWKS through Caddy over HTTPS), so a Caddy fault can present as a gateway fault. |
| **pgbackrest** (sidecar) | `docker exec "$infra-pgbackrest-1" test -f /tmp/pgbackrest-ok` | Idles "degraded" **by design** when `archive_mode=off` or the repo is unreachable (ADR-0108) — that's not a crash. Prove the repo: `docker exec -u postgres "$infra-postgres-1" pgbackrest --stanza=collective check` (it refuses to run as root). On a three-layer box the sidecar is not run while `bootstrap.conf` turns archive writes off, and if its start-up check fails it exits and Docker restarts it until the check passes (`docker ps -a` shows `Restarting`; `docker logs` says why). → [backups.md](../data/backups.md). |
| **security-scanner** `:7700` (sidecar, internal-only — no host port) | `docker exec "$infra-security-scanner-1" curl -fs localhost:7700/health` | Down or unreachable is **fail-closed by design** (ADR-0145): the gateway's adapter call returns `Status: "error"`, `aggregateScan` treats any erroring adapter as `inconclusive` — never `clean` — so the shield chip shows "inconclusive," the Gold rollup can't pass, and an external skill import stuck `import_status='scanning'` is deleted rather than promoted. No install/clean-grade slips through while it's down. Not gated on gateway startup (only reached when a scan runs) — restart it alone: `docker restart "$infra-security-scanner-1"`. No such container → [running compose by hand](#running-compose-by-hand). |

### Running compose by hand

Compose reads the whole compose file before it does anything, and stops if a
required variable is missing. It needs the env-file, the signing PEM (which is not
in the env-file) and the image name and tag that `deploy.sh` normally sets.

Which commands to use depends on the box
([which box](#first--which-box-and-which-channel)). A three-layer box also has an
`/etc/collective/env`, so that file alone does not mean a single stack.

**Which tag to use for the migrate commands.** After a failed migration, use the
tag of the release that failed, not the one in the `VERSION` file. `deploy.sh`
writes that file only when a whole deploy succeeds, so it still names the old
release, whose image does not hold the new migration and reports nothing pending.
The failed tag is the one you gave `deploy.sh`. For an automatic deploy, find the
`deploy.sh ... failed` line in `/var/log/collective/autoupdate.log`. Put the tag in
place of `<failed-tag>`.

#### Single-stack box

Check the schema's migrations:

```bash
sudo bash -c 'cd /opt/collective &&
  export COLLECTIVE_SIGNING_KEY_PEM="$(cat /etc/collective/collective-signing.pem)" \
         COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective- \
         COLLECTIVE_IMAGE_TAG=<failed-tag> &&
  docker compose -f compose.yml --env-file /etc/collective/env run --rm --no-deps migrate status'
```

Run the pending migrations again:

```bash
sudo bash -c 'cd /opt/collective &&
  export COLLECTIVE_SIGNING_KEY_PEM="$(cat /etc/collective/collective-signing.pem)" \
         COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective- \
         COLLECTIVE_IMAGE_TAG=<failed-tag> &&
  docker compose -f compose.yml --env-file /etc/collective/env run --rm --no-deps migrate up'
```

Recreate the security scanner when its container is gone:

```bash
sudo bash -c 'cd /opt/collective &&
  export COLLECTIVE_SIGNING_KEY_PEM="$(cat /etc/collective/collective-signing.pem)" \
         COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective- \
         COLLECTIVE_IMAGE_TAG="$(cat VERSION)" &&
  docker compose -f compose.yml --env-file /etc/collective/env up -d --no-deps security-scanner'
```

`--no-deps` leaves Postgres and the other running containers as they are.

#### Three-layer box

Each channel has its own database, so run these for the channel that failed.
Put `prod` or `edge` in place of `<channel>`, in both places.

Check the channel's migrations:

```bash
sudo bash -c 'cd /opt/collective &&
  export COLLECTIVE_SIGNING_KEY_PEM="$(cat /etc/collective/collective-signing.pem)" \
         COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective- \
         COLLECTIVE_IMAGE_TAG=<failed-tag> &&
  docker compose -f compose.channel.yml -p collective-<channel> --env-file /etc/collective/<channel>.env run --rm --no-deps migrate status'
```

Run the channel's pending migrations again:

```bash
sudo bash -c 'cd /opt/collective &&
  export COLLECTIVE_SIGNING_KEY_PEM="$(cat /etc/collective/collective-signing.pem)" \
         COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective- \
         COLLECTIVE_IMAGE_TAG=<failed-tag> &&
  docker compose -f compose.channel.yml -p collective-<channel> --env-file /etc/collective/<channel>.env run --rm --no-deps migrate up'
```

The security scanner belongs to the infra layer, not to a channel. Recreate it by
converging that layer, which takes its image tag from `infra.env` and starts
whatever is missing or has changed. Load `bootstrap.conf` first, as the automatic
updater does. Without it the converge turns WAL archiving on even where the box has
it off:

```bash
sudo bash -c 'set -a; . /etc/collective/bootstrap.conf; set +a; /opt/collective/deploy-infra.sh'
```

## Step 3 — branch out when the fix is deep

- Disk full / WAL hoarding → [disk-full.md](disk-full.md)
- Logins failing / 401s across the app → [auth-login.md](auth-login.md)
- Usage or notifications not updating → [pipeline-stalled.md](pipeline-stalled.md)

## Step 4 — close it out

- If you hand-edited an env-file, a `VERSION` file, or any config on the
  box, reconcile it back into IaC — don't leave an undocumented manual fix.
- If the symptom isn't covered above, capture the commands you ran and the cause
  you found, and turn it into the next deep-dive (or a new row here).

---

## Appendix — provider specifics

The only steps that differ between box types. Everything else above is identical.

**Grow the root/data disk** (when `df -h /` is full):

```bash
# AWS (EBS)
aws ec2 modify-volume --region us-east-1 --volume-id <vol-id> --size <bigger>
# wait for "optimizing", then on the box:
sudo growpart /dev/nvme0n1 1 && sudo resize2fs /dev/nvme0n1p1 && df -h /

# Hetzner (Cloud Volume)
hcloud volume resize <volume> --size <bigger>      # or resize in the console
# then on the box, same last step:
sudo growpart /dev/sdb 1 && sudo resize2fs /dev/sdb1 && df -h /
```

**Fetch a secret / rebuild the env-file:**

- **AWS** — secrets live in SSM Parameter Store; `fetch-secrets.sh` renders
  `/etc/collective/env`, and on a three-layer box `infra.env`, `prod.env` and
  `edge.env` beside it.
- **Hetzner** — the provider is not yet implemented.
