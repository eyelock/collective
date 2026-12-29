# Deploy & rollback

How a release reaches the box, how to rehearse it, and how to roll back. Implements the CD half
of [ADR-0076](/architecture/adr/0076-iac-cd-pipeline-and-portability.md) (B2 slice 3); the release
trigger is the SSM-pull model of
[ADR-0126](/architecture/adr/0126-operator-capability-mechanism-aws-assume-role-mfa.md).

The model is deliberately small: **a tag builds images; the box converges to a tag via SSM; a
rollback points the channel's `DESIRED_VERSION` at an earlier tag.** There is no staging environment
and no down-migration path — the local
[containerized acceptance](/runbooks/change/containerized-acceptance.md) run is the functional rehearsal,
and the migration rule below makes "redeploy the previous tag" always safe.

Under ADR-0163 the box runs two channels (prod → `c1`+, edge → `c0`), each converged from its own SSM
parameter. The release + promotion flow across channels lives in
[channel-promotion.md](./channel-promotion.md); this runbook covers the deploy mechanics and safety.

> **Note:** the box's own autoupdate timer polls SSM independently of CI — that part needs
> no GitHub Actions involvement at all. What CI optionally adds (ADR-0125/0126): if the release
> workflow's `AWS_RELEASE_ROLE_ARN` repository variable is set (the `op-release-ci` role ARN), a
> release tag also **actively writes** `DESIRED_VERSION` via GitHub OIDC, so the box picks it up
> within ~5 min instead of waiting for an operator to run `aws ssm put-parameter` by hand. Until
> it's set, a release still publishes images to GHCR and creates the GitHub Release/forum
> announcement — the trigger job just skips with a notice. See
> [What enables the trigger](#what-enables-the-trigger).

---

## The pipeline at a glance

A tag builds images — it does **not** deploy. The box converges separately, via SSM:

```
git tag vX.Y.Z ──push──▶ .github/workflows/release.yml
                           ├─ resolve tag → commit SHA, which must be on a release branch
                           ├─ build + push every release image to GHCR  (vX.Y.Z and the SHA)
                           ├─ announce: GitHub Release + signed release manifest
                           │            (+ forum post for stable tags)
                           └─ release job (environment: production):
                                AWS_RELEASE_ROLE_ARN set? ─ no ─▶ skip (notice), workflow still green
                                                          └ yes ─▶ assume op-release-ci via OIDC →
                                                                   aws ssm put-parameter /collective/<channel>/DESIRED_VERSION=vX.Y.Z

(role not configured, or a manual override) operator ──▶ aws ssm put-parameter /collective/<channel>/DESIRED_VERSION = vX.Y.Z
                           │
box: autoupdate.sh (systemd timer, every 5 min)
   ├─ prod  DESIRED_VERSION changed? ─▶ deploy.sh --channel prod <tag>   (rejects a pre-release tag)
   └─ edge  DESIRED_VERSION changed? ─▶ deploy.sh --channel edge <tag>   (accepts any tag)
```

`/opt/collective/deploy.sh --channel <channel>` on the box does the real work (against that channel's DB) — **note the on-box path is flat, not `infra/prod/`**: the release ships a tarball of scripts extracted directly into `/opt/collective/`, it does not mirror the repo's directory structure. `infra/prod/deploy.sh` (this repo's path) and `/opt/collective/deploy.sh` (the box's path) are the same script content at release time, but only the latter path exists on a live box.

```
fetch secrets ─▶ self-heal config ─▶ pull ─▶ goose up ─▶ up -d ─▶ health-poll ─▶ verify gate ─▶ summary
                      │                  │                                          │
                      │                  └─ on migrate failure: ABORT, old stack    │
                      │                     untouched (no up -d)                     │
                      │                                                              └─ on verify failure: ABORT
                      └─ render-config.sh re-asserts canonical config (#241)            (rolled but not "done")
```

**Self-heal (#241).** Before the rollout, `deploy.sh` runs
`render-config.sh --merge /etc/collective/env`, which re-derives every non-secret
value (issuer, public URLs, ports, OIDC realms, Caddy hosts) from
`INSTALLATION_DOMAIN` and re-asserts it over the env-file — secrets and operator
knobs (`ANTHROPIC_MODEL`, `CADDY_ACME_EMAIL`) are preserved. A box that booted
with a stale `COLLECTIVE_ISSUER` heals itself on the next deploy; the merge is a
no-op on a correct box. The drift it heals is printed in the deploy log.

**Verify gate (#241).** As its final step `deploy.sh` runs
`provision-verify.sh` — `COLLECTIVE_ISSUER == GATEWAY_PUBLIC_URL` (and the gateway
advertises it), the platform trio exists per collective, welcome guide +
concierge respond, `pgbackrest check` is green. A deploy is **not done until the
gate is green**; a red gate aborts the deploy (the stack is rolled but flagged),
and `autoupdate.sh` retries on the next tick. Break-glass: `COLLECTIVE_SKIP_VERIFY=1`.
Run the gate any time for ongoing health: `/opt/collective/provision-verify.sh`.

### What the updater verifies

Each release carries `release-manifest.json` (version, commit, image digests) and its signature as
release assets ([ADR-0188](/architecture/adr/0188-releases-deploy-what-they-can-verify.md)).
`autoupdate.sh` verifies them, then takes the box scripts from that commit and the images from those
digests. Verified manifests are kept in `/opt/collective/releases/`. A version that is not
`vX.Y.Z` or `vX.Y.Z-rc.N` is ignored; a release with no verified manifest is not deployed, and the
updater log says why. The releases from before manifests are listed in `release-lib.sh` and deploy
from their listed commit.

The prod channel and the infra layer run only commits on `main`; edge also runs commits on `develop`
or `hotfix/*`. The updater checks this itself. Dispatch the
workflow from `main` or from the tag, since the updater accepts no other signing ref.

### Which images

Every service in the release matrix (`.github/workflows/release.yml`) is built and pushed: the six
app tiers `gateway`, `registry`, `logger`, `meter`, `notifier`, `web`, plus `concierge`,
`collective-mcp`, `migrate`, the operator one-shots `rewrap-root-key` / `provision-partner` /
`demo-seed`, the custom `postgres` (+ pgBackRest) image, and the security-shield sidecar
`security-scanner` (ADR-0145, S6). Each is published as `ghcr.io/eyelock/collective-<service>` with
**two tags**: the release tag (`vX.Y.Z`) and the release commit SHA. Don't hardcode a count here —
read the matrix's `include:` list as the source of truth when checking whether a new service made it
into a release.

`security-scanner` is internal-only in `compose.yml` — no host port, no Caddy route, reached by the
gateway over the compose network at `SECURITY_SCANNER_URL` exactly like `logger`/`meter`. It has its
own healthcheck (so the deploy verify-gate can see it's up) but no `depends_on` gate on the gateway —
the shield is only reached when a scan is actually triggered, not at gateway boot. See
[incident/service-down.md](/runbooks/incident/service-down.md) for its fail-closed behavior when down.

`mock-runtime` is **acceptance-only and never published** — it exists for the local e2e parity run
(`make images` builds it; the [acceptance runbook](/runbooks/change/containerized-acceptance.md) uses it),
not for the box.

---

## Cutting a release / promoting a candidate

The release + promotion flow — cut an `-rc` off develop (or a hotfix branch), validate it on the
**edge** channel (`c0`), then the stable tag from main to the **prod** channel (`c1`+) — lives in
[channel-promotion.md](./channel-promotion.md) and the `collective-release` skill. You never run a
build by hand: the pipeline reacts to the tag, and you converge a channel by setting its SSM
`DESIRED_VERSION`. The rc-on-edge step is the functional rehearsal — the first stable deploy already
has a tested rollback target and the pipeline has been exercised in full.

### Monitoring a deploy

The image build is a GitHub Actions run; the deploy itself happens on the box:

```bash
gh run list --workflow=release.yml --limit 1                              # image build + announce
ssh deploy@<box-ip> 'sudo tail -f /var/log/collective/autoupdate.log'     # the deploy
ssh deploy@<box-ip> 'cat /opt/collective/prod.VERSION /opt/collective/edge.VERSION'
```

`autoupdate.log` is the audit trail for a deploy: pull, migrate, rollout, and the per-service health
summary land there. The `release` job's own log (when configured) only shows the build/push and the
`DESIRED_VERSION` set — the actual deploy happens **later on the box**, not in the Actions run, so
watch it via CloudWatch (if log shipping is on) or the autoupdate log directly (see
[What enables the trigger](#what-enables-the-trigger)).

---

## Rollback

Forward-only. A rollback **redeploys an earlier tag's images without running migrations** — point the
channel's `DESIRED_VERSION` at the prior tag; `autoupdate.sh` detects the version regression and runs
`deploy.sh` in `--rollback` mode. If the release role is configured (ADR-0125/0126), dispatch the
workflow rather than reaching for AWS credentials directly:

```bash
gh workflow run release.yml --ref main -f tag=v0.5.0          # sets DESIRED_VERSION=v0.5.0; the box pulls it
```

or set it directly with the release capability (no workflow, e.g. the role isn't wired up yet):

```bash
AWS_PROFILE=collective-release-admin aws ssm put-parameter --region us-east-1 \
  --name "/collective/prod/DESIRED_VERSION" --value "v0.5.0" --type String --overwrite
```

or, on the box directly (Support·Operate — e.g. if autoupdate is wedged), for one channel:

```bash
sudo /opt/collective/deploy.sh --channel prod --rollback v0.5.0
```

Why no down-migration, ever: migrations are **forward-only and one-version backward compatible**
(the standing constraint from ADR-0076). "New schema, old code" is always a safe state, so the
previous release runs cleanly against the newer schema — and re-deploying the older tag runs
`goose up` against its **smaller** migration set, which is already satisfied, so it is a no-op (no
`--rollback`/skip-migrations flag needed). The incident playbook stays one line: **set
`DESIRED_VERSION` to the previous tag.** If the box itself is lost, the recovery procedure is the
portability drill (B2 slice 4), not a rollback.

---

## The migration failure mode

`deploy.sh` runs `goose up` **before** the rollout, as a one-shot. The sequencing is the safety
property:

- **Migration fails** → the script aborts **before** `up -d`. No container is recreated; the
  running stack keeps serving on the old schema. Fix the migration, re-tag (or re-dispatch), deploy
  again. Nothing was half-applied to the live stack.
- **Migration succeeds, a service then fails health** → the script reports the unhealthy service
  (with its last log lines), leaves the stack up for inspection, and exits non-zero. Because the
  schema is forward-compatible, the previous release still runs on it: roll back by setting
  `DESIRED_VERSION` to the previous tag (see [Rollback](#rollback)).

`deploy.sh` also aborts cleanly if the **image pull** fails (e.g. a tag that was never built) — the
old stack is untouched, since nothing has changed yet at that point.

---

## The release that adds pgvector (#991)

This release's postgres image gains the `vector` extension (`postgresql-16-pgvector`), and a migration runs `CREATE EXTENSION vector`. A human does these steps through the release; nothing automated does them for you:

1. Take a pgBackRest backup first (`infra/prod/restore.sh` documents the restore path if it is needed).
2. Deploy the new postgres image before, or together with, the release whose migration enables the extension. A box still running the old image fails that migration with `extension "vector" is not available`.
3. Rollback: the migration's Down drops the extension, so the old image is safe to return to only after Down has run, or if no `vector` column exists yet.

## The release that proves external handles (v0.9.4)

Members' handles in Slack, GitHub, Jira and email count only once proven ([ADR-0135](/architecture/adr/0135-external-identity-resolution.md)). No operator step is needed.

**One migration.** It adds three tables, `external_identities`, `external_identity_challenges` and `integration_moves`, copies each member's existing identity links into the first as not proven, and gives each affected active member one in-app notice. It changes no existing table. `identity_links` is left in place, unused.

**After the deploy**, a handle linked earlier counts for nothing until its member proves it: their outside messages show the outside name, their email replies are refused, and mirrored posts carry their Collective name. Proving an email address needs the collective's notification sender; proving a GitHub or Jira account needs the integration's webhook secret.

From this release, a proof does not count for messages stored before the integration was last pointed at another system, when that move came ahead of the proof. Moves made before the upgrade were not recorded, so a later proof can still be credited across one. This affects only messages stored since v0.9.0. The same is true of a move made while rolled back to v0.9.3.

From this release, pointing a GitHub or Jira integration at another server also clears its webhook secret, unless the edit brings a different one: enter a new secret in Collective and on the new server, or nothing from it arrives. An integration moved before the upgrade, or while rolled back, kept its secret. If the old server can still send to it, change the secret.

**Rolling back to v0.9.3 works** (redeploy the tag, as under [Rollback](#rollback)), and brings the earlier behaviour back:

- every link made before the upgrade counts again without proof;
- links made since the upgrade are missing, and links removed since then return;
- a member with a record in the new tables cannot be purged: it is refused as having history.

Going forward again keeps the proofs, which stay in the new tables. Links made or removed while rolled back are not carried into them: a member links a missing handle again, or removes one that has returned.

## Durable data is safe from `docker compose` (ADR-0130, #292)

The durable volumes — `collective-prod_postgres-data` (all Postgres **and**, since ADR-0123, all
Keycloak member logins), `collective-prod_caddy-data`, `collective-prod_caddy-config` — are declared
`external: true` in `compose.yml`. **Compose can never create, recreate, or delete them**, so the
`Volume "…" exists but doesn't match configuration … Recreate (data will be lost)?` prompt cannot
appear on any invocation — not even a bare `docker compose up` that forgets the box overlay, and not
even one answered `yes` or run with `--force`.

- `deploy.sh` and `restore.sh` call `ensure-data-volumes.sh` before the rollout. It creates the
  volumes only if missing (bind-mounted to `/mnt/collective-data/<vol>` on a data-volume box, plain
  elsewhere) and **leaves an existing volume exactly as-is** — a pure no-op on an established box.
- Because external volumes are looked up by name, never managed, a manual `docker compose -f
  compose.yml up <service>` to poke one container is now safe with or without the overlay. (Still
  prefer layering the box overlay — `-f compose.yml -f compose.realm-prod.yml -f
  compose.data-volume.yml`, the value of `COLLECTIVE_COMPOSE_OVERLAY` in `/etc/collective/env` — so
  everything else renders as the deploy sees it.)
- `docker compose down` / `down --remove-orphans` never touch external volumes. `down -v` only drops
  *managed* volumes, so it cannot drop these either.

---

## What lives where on the box

`deploy.sh` reads these (all overridable by env, defaults shown):

| Path | What | Owner |
|---|---|---|
| `/opt/collective/compose.yml` | the prod compose file | shipped with the release |
| `/opt/collective/ensure-data-volumes.sh` | creates the `external` durable volumes if missing; no-op on an established box (ADR-0130) | shipped with the release |
| `/opt/collective/render-config.sh` | single source of canonical non-secret config (#241) | shipped with the release |
| `/opt/collective/provision-verify.sh` | end-to-end correctness gate (#241) | shipped with the release |
| `/etc/collective/env` | secrets + declared inputs (root-only, `0600`); canonical config re-asserted each deploy | cloud-init writes the bootstrap-minimum; `render-config.sh` fills the rest. [env.example](../../../infra/prod/env.example) is the catalogue |
| `/opt/collective/deploy.sh` | the release-pinned deploy script | `autoupdate.sh` downloads the release tarball for the desired tag and installs it |

The deploy script pins the image coordinates itself
(`COLLECTIVE_IMAGE_PREFIX=ghcr.io/eyelock/collective-`, `COLLECTIVE_IMAGE_TAG=<tag>`) — they are not
in the env-file. Unset (local acceptance) compose defaults to `collective-<service>:dev`.

---

## How the deploy happens (SSM, not the tag)

The release workflow **builds and publishes images**, always — that part needs no AWS access and is
provable with no credentials. The box converges to a tag via SSM on its own timer: set
`/collective/prod/DESIRED_VERSION` (or `/collective/edge/DESIRED_VERSION`) and `autoupdate.sh` runs
`deploy.sh --channel` within ~5 minutes (ADR-0163). The full prod/edge promotion flow lives in
[channel-promotion.md](./channel-promotion.md).

Optionally (ADR-0125/0126), the workflow's `release` job also **actively writes** `DESIRED_VERSION`
itself via keyless GitHub OIDC — no SSH key or host secret — so a tag reaches the box without an
operator running `aws ssm put-parameter` by hand. With the role unconfigured, the `release` job skips
with a notice and every other part of the pipeline (build+push+announce) is unaffected.

## Secrets & variables the release workflow needs

Declared here but created by the operator. Configure under **Settings → Secrets and variables →
Actions** (variables) and **Settings → Environments** (the `production` environment, for the OIDC
trigger).

### Repository variables (non-secret)

| Variable | Purpose | Effect when absent |
|---|---|---|
| `ANNOUNCE_GATEWAY_URL` | public URL of the prod-channel collective, e.g. `https://c1.collectives.eyelock.net` — no separate gateway subdomain; Caddy path-routes `/v1/*` to the gateway on the same host (see secrets-setup.md §E) | forum post skipped; GitHub Release still created |
| `AWS_RELEASE_ROLE_ARN` | the `op-release-ci` role to assume (`terraform output release_ci_role_arn`) | **release job skips** with a notice; build+push+announce still run |
| `AWS_REGION` | region for the SSM call | defaults to `us-east-1` |
| `SSM_PREFIX` | prefix of the `DESIRED_VERSION` param | defaults to `/collective/prod` |

`AWS_RELEASE_ROLE_ARN` is the gate. With it unset, every release publishes images and the trigger is
a clean no-op — so the build pipeline is provable without touching AWS.

### Secrets

| Secret | Purpose |
|---|---|
| `ANNOUNCE_TOKEN` | bearer token for the gateway's release-announce endpoint; must equal `RELEASE_ANNOUNCE_TOKEN` in `/etc/collective/env` — see [secrets-setup.md §E](/runbooks/lifecycle/secrets-setup.md#e-optional-operator-features) |
| `GITHUB_TOKEN` | auto-provided; grants `packages:write` for the GHCR push — nothing to create |

The trigger itself stores **no AWS key** — `aws-actions/configure-aws-credentials` exchanges the
workflow's OIDC token for short-lived STS credentials at run time.

The env-file secrets that the *stack* reads (DB password, root key, signing PEM, …) live in
`/etc/collective/env` on the box, not in Actions. See
[secrets-setup.md](/runbooks/lifecycle/secrets-setup.md) for that catalogue.

### The `production` environment

Create a **`production`** environment (Settings → Environments). The OIDC trust pins
`…:environment:production` (ADR-0126). The build, announce and `release` jobs declare it. Optionally add protection
rules (required reviewers / a wait timer) to turn the environment into a **deploy-approval gate**.

---

## What enables the trigger

- **Provable without AWS:** on a tag the workflow builds + pushes images to GHCR; the `release` job
  skips with a notice when `AWS_RELEASE_ROLE_ARN` is unset. So the build pipeline is provable with no
  AWS access. `deploy.sh` is shellcheck-clean and its logic is exercised against the local acceptance
  stack.
- **To enable the pull trigger:** apply the Terraform with `enable_github_oidc = true`, create the
  `production` environment, and set `AWS_RELEASE_ROLE_ARN` to the `release_ci_role_arn` output. A tag
  then sets `DESIRED_VERSION` and the box's autoupdate timer pulls within ~5 min.
- **Watching a deploy:** the box pulls asynchronously, so the workflow goes green when the version is
  *set*, not when the deploy *lands*. Watch the real deploy with
  `aws logs tail /collective/prod/box --follow` (if log shipping is on, ADR-0125 Observe) or, via
  Support·Operate, `journalctl -u collective-update` /
  `tail -f /var/log/collective/autoupdate.log`.
- **If the box doesn't pull:** autoupdate may be wedged. Fall back to a manual deploy on the box
  (Support·Operate): `sudo /opt/collective/deploy.sh --channel prod <tag>`.

---

## Manual on-box operations

Three gotchas below aren't obvious from `deploy.sh`'s own source and are captured here so they do not have to
be re-derived.

### Gotcha 1 — `sudo` strips env vars set before it

```sh
SECRET_SOURCE=ssm sudo /opt/collective/deploy.sh --channel prod v0.7.0   # WRONG
```
This sets `SECRET_SOURCE` for the `sudo` process itself, not for `deploy.sh`, which `sudo` execs
under a reset environment. `deploy.sh` silently falls back to its defaults (`SECRET_SOURCE=file`,
`ENV_LAYOUT=single`) — it does not error, it just quietly does the wrong thing (validates the
existing env-file instead of re-fetching from SSM). The fix is to set the vars **after** `sudo`, on
the command sudo execs:
```sh
sudo SECRET_SOURCE=ssm ENV_LAYOUT=split /opt/collective/deploy.sh --channel prod v0.7.0
```
This alone isn't enough on a split-layout box, though — see Gotcha 2.

### Gotcha 2 — split-layout secrets need `INSTALLATION_DOMAIN` + `CADDY_ACME_EMAIL` too

`ENV_LAYOUT=split` requires `INSTALLATION_DOMAIN` and `CADDY_ACME_EMAIL` (`fetch-secrets.sh`
aborts immediately without them: `ENV_LAYOUT=split needs INSTALLATION_DOMAIN`). These normally
come from `/etc/collective/bootstrap.conf`, written once by cloud-init and auto-sourced by
`autoupdate.sh` (`set -a; . /etc/collective/bootstrap.conf; set +a`) before it ever calls
`deploy.sh` — so the *automatic* 5-minute-timer path never hits this. A manual invocation has to
reproduce that sourcing itself, correctly (mirrors `autoupdate.sh`'s own pattern rather than
hand-guessing the values):
```sh
sudo bash -c "set -a; . /etc/collective/bootstrap.conf; set +a; /opt/collective/deploy.sh --channel prod v0.7.0"
```
This single command supersedes Gotcha 1's fix too — `bootstrap.conf` already carries
`SECRET_SOURCE=ssm` and `ENV_LAYOUT=split`, no need to also set them by hand.

### Gotcha 3 — force-recreating ONE service (no version change) needs three exports `deploy.sh` normally makes for you

Sometimes you don't want a full channel deploy (no image/tag change) — just to make a running
container pick up a secret you just fixed in its env-file. `docker compose up -d --no-deps
--force-recreate <service>` isn't enough on its own; `compose.channel.yml` requires three things
`deploy.sh` normally exports before ever calling `docker compose`, and a bare manual invocation
doesn't have them:
```sh
export COLLECTIVE_SIGNING_KEY_PEM="$(sudo cat /etc/collective/collective-signing.pem)" \
       COLLECTIVE_IMAGE_PREFIX="ghcr.io/eyelock/collective-" \
       COLLECTIVE_IMAGE_TAG="v0.7.0"   # match whatever's actually deployed — check *.VERSION first
sudo -E docker compose -f /opt/collective/compose.channel.yml -p collective-<channel> \
  --env-file /etc/collective/<channel>.env up -d --no-deps --force-recreate <service>
```
Note `sudo -E` (not bare `sudo`) — same Gotcha 1 env-stripping problem applies to the exported vars
above. Missing `COLLECTIVE_SIGNING_KEY_PEM` fails with `error while interpolating
services.gateway.environment.COLLECTIVE_SIGNING_KEY_PEM: required variable ... is missing a value`.
Missing the image vars fails with `pull access denied for collective-<service>` (compose silently
falls back to the `:dev` tag default, which doesn't exist on GHCR).

**Verify the recreate actually took** — an env-file change doesn't always trip compose's own
change-detection, so a plain `up -d` (without `--force-recreate`) can silently no-op and leave the
stale container running even after the file is correct. Check the file, then the container's
**configured** env via `docker inspect` — **not** `docker exec <container> env`. The app images are
minimal/distroless with no shell utilities at all; `env`, `printenv`, etc. all fail with `executable
file not found in $PATH`, which — piped through `grep` — silently looks exactly like "the variable
is empty" if you only glance at the (empty) output instead of the actual exit/error.
```sh
sudo grep -c <VAR_NAME> /etc/collective/<channel>.env                                    # is it in the file?
sudo docker inspect collective-<channel>-<service>-1 --format '{{json .Config.Env}}' \
  | tr ',' '\n' | grep <VAR_NAME>                                                         # is it in the container's CONFIGURED env?
```
If the first is non-zero and the second is empty, the container genuinely wasn't recreated with the
new value — force-recreate it (see above). If both show the value, the container is correctly
configured — don't reach for `docker exec ... env` to double-check; on these images it will lie.
