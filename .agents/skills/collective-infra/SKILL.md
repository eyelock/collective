---
name: collective-infra
description: Infrastructure knowledge — docker compose layout, Postgres schema entry points, Keycloak realms, the outbox/logger/meter pipeline timing, CI workflows, sensor scripts, AWS deployment and Terraform safety protocol. Load this when working on `infra/`, `docker-compose.yml`, `.github/workflows/`, the `make dev*` targets, or anything to do with service boot order / health. MANDATORY when touching any Terraform/OpenTofu files.
metadata:
  last-verified: "2026-06-24"
  audit-issue: "317"
---

# ⚠️ Terraform/OpenTofu safety — non-negotiable

Before you touch **any** `.tf`/`.tofu` file or run **any** `tofu`/`terraform` command, read
[`references/aws-terraform.md`](references/aws-terraform.md) and follow its full protocol.
The hard rules, inline so you cannot miss them:

- **Read state first.** `tofu state list` before editing. Any resource in state but not in
  config is DESTROYED on the next apply. **ADD** to `.tf`; never rewrite a file from scratch.
- **Plan, then stop.** Run `tofu plan`; STOP and show the maintainer if you see any `destroy` or
  `must be replaced` not explicitly intended. Never `apply` silently.
- **Never** run `tofu destroy`, `tofu state rm`, or any state import/mv/rm without an
  explicit, specific go-ahead.

Why: a rewrite-from-scratch can queue a plan that destroys the production KMS
key. `references/aws-terraform.md` has the full protocol plus
the AWS reference (state backend, the box, KMS, SSM, DNS, secret generation, prod deploy layout).

---

# Collective — infra primer

## Docker layout

`docker-compose.yml` is the source of truth. Project name is pinned to `collective` so `make dev-down` works from any cwd. Services:

| Container | Image | Port | Role |
|---|---|---|---|
| `postgres` | `pgvector/pgvector:pg16` (Postgres 16 + pgvector) | 5432 | Sole data store — every service connects here |
| `keycloak` | `quay.io/keycloak/keycloak:24.0` (dev mode) | 8080 | OIDC. Realms `c0`/`c1` auto-imported from `infra/keycloak/*.json` (`--import-realm`); Postgres-backed (ADR-0123). See **Keycloak realms** below |

App services run on the host (not in compose) — `mprocs` drives them via `air` (Go) or `pnpm run dev` (concierge TS). The split keeps hot-reload responsive while infra stays stable.

## Postgres bootstrap

Schema is managed by **goose migrations** in `tools/migrate/migrations/` (ADR-0053). `00001_baseline.sql` is the full schema snapshot; every change since is its own timestamped migration. `make dev-infra` applies them (runs `migrate up`) once Postgres is healthy — the Postgres image no longer seeds the DB. The migrator is a dedicated binary (`tools/migrate`, goose-as-library, migrations embedded via `embed.FS`); CI and `tests/e2e/run-all.sh` apply migrations the same way before services start.

**Changing the schema (do this, don't recreate the DB):** never edit `00001_baseline.sql`. Run `make migrate-create NAME=<desc>` to scaffold a new timestamped migration, write additive `-- +goose Up` / `-- +goose Down` SQL (wrap any statement containing inner `;` — functions, DO-blocks, literals/comments with semicolons — in `-- +goose StatementBegin`/`StatementEnd`), then `make dev-infra` to apply. Inspect with `make migrate-status`; roll back the last one with `make migrate-down`.

`make clean && make dev-infra` still does a full volume-destroying rebuild (re-applies every migration from scratch) — needed only to reset data, not to pick up schema changes. Truncate just transient tables with `make test-reset` (calls `tests/e2e/reset.sh`).

**Adding/updating/retiring an LLM catalogue model** (`llm_models` / `llm_price_book`) has its own sharper failure modes than a generic schema change — load `collective-llm-models` instead of improvising here.

Connection: `postgres://collective:dev@localhost:5432/collective?sslmode=disable`. Open psql with `make psql`.

Key tables (in dependency order):
- `collectives` — tenant root
- `partners` — users (collective-scoped)
- `roles`, `permissions`, `role_permissions`, `role_assignments` — RBAC (ADR-0015)
- `workspaces` — Partner-owned namespaces (one per Partner per collective, ADR-0017)
- `agents`, `agent_acls`, `acl_changes` — agent registry + access control + audit
- `outbox_events` — write-ahead log; sole producer = gateway, sole consumer = logger
- `interactions` — drained from outbox
- `usage_aggregates` — projected from interactions by meter
- `notifications` — projected from interactions by notifier
- `review_threads`, `review_turns` — C3 multi-turn threads
- `consultancy_intent` — captured C3 leads

## Keycloak realms

Keycloak runs `start-dev --import-realm`, importing **one realm per collective** from
`infra/keycloak/*.json` (mounted at `/opt/keycloak/data/import`). Dev ships two:
`realm-c0.json` (realm `c0`) and `realm-c1.json` (realm `c1`) — realm-per-collective is
the tenant boundary (ADR-0103/0104). There is **no** single `collective` realm.

- Realms: `c0`, `c1` (prod generates more from `infra/prod/keycloak/realm-template-prod.json` via `infra/prod/gen-realms.sh`)
- Clients (per realm): `collective-platform` (public, PKCE — the web UI; services also authenticate as this via `OIDC_CLIENT_ID`), `collective-provisioner` (service account for tenant provisioning), `mcp-inspector`
- Users (c0): `kai`, `sam`, `noor`, `priya` (plus `jo`, `marcus`) — all password `dev`, each with a `partner_id` claim mapping to their seed UUID
- Roles: minimal — most authorisation lives in Postgres `role_assignments`, not Keycloak
- **Datastore (ADR-0123):** Keycloak persists to Postgres (`collective` DB, `keycloak` schema), not embedded H2. Realms survive `docker compose down`; `make dev-reset` wipes them.

JWKS endpoint is **per realm**: `http://localhost:8080/realms/<realm>/protocol/openid-connect/certs` (e.g. `…/realms/c0/…`) **in dev**. Both concierge and gateway validate independently and across **all** configured issuers (multi-issuer, ADR-0104) — defence in depth.

### The `/auth` context-root trap (dev ≠ prod) — and three things people conflate

**Dev serves realms at `/realms/…`; prod serves them at `/auth/realms/…`.** Prod's base `infra/prod/compose.yml` sets `KC_HTTP_RELATIVE_PATH=/auth`, so the dev URL above **404s on a prod-shaped stack**. When debugging a prod-like Keycloak, keep three *independent* things straight:

| Thing | Set by | Dev | Prod |
|---|---|---|---|
| **Serving path** (where endpoints actually live) | `KC_HTTP_RELATIVE_PATH` | none → `/realms/…` | `/auth` → `/auth/realms/…` |
| **Issuer** (`iss` in every token; `OIDC_ISSUER_URL(S)` must equal it **exactly**) | `KC_HOSTNAME_URL` + `/realms/<realm>`, or derived from the request when unset | `http://localhost:8080/realms/<realm>` | `https://<slug>.<domain>/auth/realms/<slug>` (carries `/auth`) |
| **JWKS fetch URL** | `libs/auth/auth.go` builds `OIDC_JWKS_BASE_URL + issuer.Path + /certs` | issuer as-is | **bare** base `http://keycloak:8080` + issuer path (which already has `/auth`) |

So prod puts `/auth` **in the issuer path** and keeps `OIDC_JWKS_BASE_URL` a **bare host**; the auth lib path-builds them together. A gateway `JWKS priming failed … 404` almost always means the issuer/JWKS/serving triad disagree on `/auth`. Note the issuer a running Keycloak *advertises* (`…/.well-known/openid-configuration`) can **omit** `/auth` even while it *serves* under `/auth` — because `KC_HOSTNAME_URL` sets the issuer base but `KC_HTTP_RELATIVE_PATH` sets the routing; they're orthogonal.

### Debugging a prod-like drill/replica — method

`infra/prod/render-config.sh` is the **authoritative** prod env generator. When a prod-shaped stack (the DR drill, an acceptance box, any replica) won't boot: **static-diff its config against `render-config.sh` and read `libs/auth/auth.go`/`compose.yml` BEFORE iterating on a slow box.** The DR drill's own `env.drill.example`/`compose.drill.yml` are a *hand-maintained parallel* that can drift from `render-config.sh`, so compare against the generator first. Before calling a restore "proven", run `restore.sh`'s own verify query (`partners`/`interactions`/`data as of`) and mint a real token against the restored realm.

## The outbox pipeline

A core invariant: gateway never writes directly to `interactions`, `usage_aggregates`, or `notifications`. Everything goes through `outbox_events` first.

- **Logger** drains `outbox_events → interactions` every 500ms. Sole consumer; idempotent via `processed_at`. Events that repeatedly fail are bounded-retried then moved to a **dead-letter** table, and a projection-integrity sweep reconciles drift (ADR-0129) — the pipeline never silently drops or stalls on one poison event.
- **Meter** projects `interactions → usage_aggregates` every 500ms via `meter_checkpoint(last_recorded_at)`.
- **Notifier** projects `interactions → notifications` every 500ms via `notifier_checkpoint(last_recorded_at)`. Re-derivable from scratch by resetting the checkpoint. Booking notifications are marked per row instead (`schedule_events.notified_at`, ADR-0137).

**Timing implication for tests:** anything that checks downstream tables after a gateway action must `sleep 2` to let all three ticks land. 

## CI workflows

`.github/workflows/`:
- **ci.yml** — two-tier (ADR-0176): a PR pays for what its base branch protects. Fires on push to `main`/`develop`/`hotfix/*` and on **every** pull_request regardless of base branch. Tier 1 (all PRs, including stacked PRs into a feature branch): cheap guards (docs/ADR/skills/api-lint/e2e-order/abstraction/CSS-regrow) + `unit-test`, and, once the PR is ready (a draft skips it, whatever its base), `quality` (`make fmt-check` + `make lint`) — ~5-6 min. Tier 2 (ready PRs into `develop`/`main`, plus pushes): adds `e2e-test` (full-stack E2E suite, runs in parallel with unit-test) and `coverage` (per-service profiles + the diff-coverage gate vs the base branch). `all-clear` is the single status branch protection requires; it stays green when heavy jobs skip (docs-only change, draft PR, or Tier-1 PR). Label any PR `run-e2e` to opt into the full E2E suite early (runs via e2e-nightly.yml).
- **e2e-nightly.yml** — full E2E suite on a nightly cron, manual dispatch, or the `run-e2e` PR label. Never sets a real vendor key.
- **release.yml** — builds service images to GHCR on a pushed tag (see `collective-release`).
- **protect-main.yml** — enforces the main-branch merge policy.

Pushing a branch without opening a PR still fires nothing; a ready stacked PR now costs a Tier-1 run (~11 job-minutes) instead of (previously) running no CI at all, and the full E2E bill is paid once at the consolidation PR into develop. The `changes` paths-filter treats `.claude/**`, `.agents/**` (the harness manifest, dev skills and agents, and the plugins), and docs as non-code, so the heavy jobs skip for harness/doc-only edits.

## Sensors (the YNH feedback surface)

The scripts live under `tools/sensors/` (`docs-check` is `tools/docs-check.sh`). Each prints its result to **stdout**, as text or JSON (no cache files — capture stdout yourself if you want to diff against a prior run):

| Script | Surface | Notes |
|---|---|---|
| `coverage.sh` | per-service line coverage + overall | JSON to stdout; web is the biggest gap |
| `diff-coverage.sh` | coverage of changed lines vs the base branch | text; exit 1 under threshold, 2 cannot run |
| `lint.sh` | golangci-lint across every Go module | text, exits 1 on findings |
| `suppressions.sh` | count of directives that silence a linter or type checker | text, exits 1 if there are any; ratchets on the count |
| `docs-check.sh` | `docs/feature-reference/` against its `order.yaml` | text, exits 1 on a missing file or entry |
| `web-health.sh` | `/health` curl across all 6 service ports | JSON per port |

Three more sensors point at existing surfaces with no script needed:
- `build` → `make build`
- `unit-tests` → `make test`
- `e2e-status` → `tests/e2e/last-run.json` (written by `tests/e2e/run-all.sh`)

The ynh harness manifest (`.agents/harness/plugin.json`) declares all nine and their tolerances. The existing `lint` and `suppressions` findings are a tracked baseline (`.ynh/baseline/`, see CONTRIBUTING.md): their scripts exit 1, and `ynh check` blocks only on new ones.

## Common operational gotchas

- **Docker daemon wedges** — sometimes the macOS `com.docker.vmnetd` helper zombies. Fix: `sudo killall -9 com.docker.vmnetd` then restart Docker Desktop.
- **Stale port holders** — `make dev` releases :7100–7500 itself, but if you killed mprocs ungracefully, a residual `air` process might still hold a port. `make ps` shows what's listening.
- **`docker compose down` from anywhere** — works because the compose project name is pinned to `collective` in `docker-compose.yml`.
- **Logger duplicates** — if multiple `logger` processes run (e.g. crash + restart without cleanup), you get duplicate `outbox_id` inserts. Process hygiene matters; `make dev` enforces single instance.

---

# AWS / Terraform / prod box

All AWS + Terraform detail lives in [`references/aws-terraform.md`](references/aws-terraform.md):
the full Tofu safety protocol, the S3 state backend (ADR-0110/0111), the EC2 box, the KMS key,
the SSM parameter catalogue, DNS, secret generation, and the prod deploy layout. **Read it
before any infra change to prod** — the hard guardrails are also inlined at the top of this skill.
