<!-- audience: operator -->
# `infra/prod/` — production box scripts & config, by lifecycle

This directory is flat, so here's the map: which script/config belongs to which
phase of a box's life. Everything here runs **on the box** or **targets a box**;
the Terraform that *creates* the box lives in `../terraform/`.

## Lifecycle map

### 1. Provision — stand up / converge a box's tenants
| File | Purpose |
|---|---|
| `provision.sh` | Converge the box's collectives to the declared SSM manifest (ADR-0112). |
| `provision-verify.sh` | End-to-end correctness gate after provisioning (#241). |
| `manifest-add.sh` | Add/update one collective in the SSM `COLLECTIVES_MANIFEST`. |
| `gen-secrets.sh` | Mint the boot-trust secrets for a **new** deployment (run once). |
| `gen-realms.sh` | Generate per-collective Keycloak realm JSON from the template. |

### 2. Boot-time config & secrets — run on every deploy
| File | Purpose |
|---|---|
| `fetch-secrets.sh` | Boot-trust secret fetch shim: SSM → `/etc/collective/env` (ADR-0101). |
| `fetch-backup-config.sh` | pgBackRest repo-config delivery shim (ADR-0108). |
| `render-config.sh` | Single source of canonical **non-secret** box config (#241). |
| `show-credentials.sh` | Print a box's generated passwords (read from SSM). |

### 3. Deploy & update
| File | Purpose |
|---|---|
| `deploy.sh` | Versioned deploy: pull images, render config, compose up, verify (ADR-0076). |
| `autoupdate.sh` | Box self-updater — polls SSM `DESIRED_VERSION`, verifies the release, deploys on change. |
| `release-lib.sh` | Version format, signed release manifest and image digests (ADR-0188). |

### 4. Data volumes & migration
| File | Purpose |
|---|---|
| `ensure-data-volumes.sh` | Create the durable EXTERNAL data volumes (#292, ADR-0130). |
| `migrate-keycloak-to-postgres.sh` | One-time H2 → Postgres cutover for Keycloak (ADR-0123). |

### 5. Backup & restore
| File | Purpose |
|---|---|
| `restore.sh` | The restore **engine** — pgBackRest restore into the postgres volume, replay, promote, verify. |
| `backup-verify.sh` | **Automated** lightweight check that the repo is restorable (scratch restore + `pg_controldata`). Safe on the live box; the schedulable half of the B6 gate (ADR-0108). *(Formerly `restore-drill.sh`.)* |
| `restore-drill.sh` | The **full DR drill**, of the ADR-0163 three-layer box: it hands over to `two-channel-drill.sh` (restore → `restore-transform.sh` → infra → prod + edge channels → a real login on each). `./restore-drill.sh --local` is the local proof (no AWS); `./restore-drill.sh <tag>` drills a throwaway box. `--legacy-single-stack` keeps the retired pre-cutover drill. The B6 exit gate (#312). See `docs/runbooks/data/restore-drill.md`. *(Formerly `dr-drill.sh`.)* |
| `two-channel-drill.sh` | The three-layer drill itself (`restore-drill.sh` runs it). `--local` models the restore on `make split`; with no flag it provisions a throwaway box and READS prod (SSM + the S3 repo), never writes it. |

### 6. Seed / demo
| File | Purpose |
|---|---|
| `seed.sh` | Run a collective's demo seed on the box, once (ADR-0112 P4). |
| `seed-c0.sh` | The "c0 at day 60" narrative demo-seed against a live installation. |

### 7. Ops
| File | Purpose |
|---|---|
| `suspend-c0.sh` | Kill switch for the c0 collective. |

### Offline unit tests (no AWS/Docker)
`fetch-secrets.test.sh`, `fetch-backup-config.test.sh`, `render-config.test.sh`, `seed.test.sh`.

## Compose overlays & env files

The base is `compose.yml` (prod topology). Overlays layer on top; each has a
matching env file where relevant.

| Overlay | Env | When |
|---|---|---|
| `compose.realm-prod.yml` | `env.example` | The real prod stack (hardened realm import). |
| `compose.data-volume.yml` | — | Adds the persistent external data volume (ADR-0112 P2 / ADR-0130). |
| `compose.drill.yml` | `env.drill.example` | The DR-drill box only (loopback ports, dev-realm import fallback). |
| `compose.acceptance.yml` | `env.acceptance` | Local containerized e2e parity proof (ADR-0076). |
| `compose.verify-b4.yml` | `env.verify-b4` | Local prod-realm proof on alternate ports (B4). |

## Recent renames (2026-07-05)

To disambiguate three similar "restore" names:

| Was | Now | Why |
|---|---|---|
| `restore-drill.sh` | `backup-verify.sh` | It's the *automated scratch check*, not the full drill. |
| `dr-drill.sh` | `restore-drill.sh` | The full operator DR drill is what people mean by "the restore drill". |

`restore.sh` (the engine) is unchanged. ADR-0108 predates the rename and still
says `restore-drill.sh` for the automated check — read that as `backup-verify.sh`.
