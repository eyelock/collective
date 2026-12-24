# ADR-0123 — Keycloak runs on a durable, backed-up Postgres datastore

**Status:** Accepted
**Date:** 2026-06-22
**Relates:** closes #291; builds on ADR-0108 (verified backups, app-Postgres only) and ADR-0121 (invited members get a real Keycloak login); composes with ADR-0107/0112 (provisioning self-heal + persistent data) and ADR-0053/0076 (goose migrations, forward-only); scoped per-box by ADR-0103/0104 (installation model)
**Trigger:** Keycloak holds member credentials in embedded H2, which nothing backs up

---

## Context

Keycloak ran on its **embedded H2 file database**, persisted only to the `keycloak-data` Docker volume:

```yaml
keycloak:
  # H2 by default
  volumes:
    - keycloak-data:/opt/keycloak/data
```

H2 embedded is explicitly **not production-grade** (single-file, file-locking, no online backup), and — the load-bearing problem — **pgBackRest backs up only the app Postgres (ADR-0108); Keycloak's H2 was backed up by nothing.**

This was tolerable while Keycloak held only the bootstrap admin + realm config, both re-creatable from the realm import. **ADR-0121 changed the stakes:** Keycloak now holds real user accounts + password credentials for every invited member (the partner id *is* the Keycloak `sub`). Losing the H2 store now means **losing every member's login**, not just config.

Two box-lifecycle facts make the gap acute:

- **ADR-0107** ships cloud-init with `user_data_replace_on_change = true`, so a config change can **replace the box**. Member identities survived only as long as the `keycloak-data` volume did.
- **ADR-0112** moved durable state onto a persistent EBS volume — but the *backup/restore* story (ADR-0108) only ever covered Postgres. A DR restore rebuilt the app DB and **silently lost Keycloak**.

The failure is structural, mirroring ADR-0108: **the identity store sat outside the one proven backup pipeline.** The fix is to put it *inside* that pipeline.

---

## Decision

### 1. Keycloak's datastore is the app Postgres cluster, in its own schema

Keycloak moves off H2 onto `KC_DB=postgres`, pointed at the **existing** Postgres instance, in a dedicated **`keycloak` schema** of the `collective` database:

```yaml
keycloak:
  environment:
    KC_DB: postgres
    KC_DB_URL: jdbc:postgresql://postgres:5432/collective
    KC_DB_USERNAME: collective
    KC_DB_PASSWORD: ${POSTGRES_PASSWORD}   # reused — no new secret
    KC_DB_SCHEMA: keycloak
```

Because pgBackRest backs up the **whole Postgres cluster physically** (base backups + WAL), everything in that one instance — including the `keycloak` schema — rides the **same** archive and PITR. No second backup pipeline, no new credential, no managed DB. The identity store is now restorable, not merely persistent.

The connection wiring (`KC_DB*`) is hardcoded in `compose.yml` as in-network infra constants (alongside `KC_PROXY_HEADERS`, `KC_HTTP_RELATIVE_PATH`); the password reuses the env-file's `POSTGRES_PASSWORD`. `render-config.sh` is untouched — these are not domain-derived values.

### 2. The schema is bootstrapped by a goose migration — the one universal Postgres hook

Keycloak/Liquibase populates tables in `KC_DB_SCHEMA` but does **not** create the schema. We create it with a one-line, idempotent goose migration:

```sql
CREATE SCHEMA IF NOT EXISTS keycloak AUTHORIZATION collective;
```

The migrate one-shot is the **single mechanism this repo already uses** to provision Postgres in *every* environment — dev (`make dev-infra`), CI, e2e, and each prod deploy. So dev / CI / fresh boxes / the already-populated prod box all get the schema with **zero special-casing** and no shell bootstrap. The `Down` is a deliberate no-op: dropping the schema would destroy every member's login, and migrations are forward-only in prod (ADR-0053/0076).

### 3. Keycloak is gated on the schema existing before it connects

- **Prod compose:** `keycloak` gains `depends_on: migrate: service_completed_successfully`. `deploy.sh` runs migrate explicitly, then `up -d --scale migrate=0`; an already-completed (scaled-out) one-shot satisfies the condition — the same pattern registry/gateway already rely on.
- **Dev & CI:** there is no `migrate` compose service, so the ordering is enforced in the bring-up sequence — `make dev-infra` and the CI job now boot Postgres, run `migrate up`, **then** start Keycloak.

### 4. The `keycloak-data` (H2) volume is retired

The named volume is removed from `compose.yml` and `compose.data-volume.yml`; `compose.realm-prod.yml` no longer re-states it. On an existing box the *old* named volume is left on disk (compose never auto-deletes it) as an emergency H2 fallback during cutover, and is pruned by the runbook once member logins are verified on Postgres. The cloud-init `mkdir` of `/mnt/collective-data/keycloak-data` is left in place deliberately — editing the template re-renders `user_data` and (per ADR-0107's `user_data_replace_on_change`) would force a box replacement for the sake of one vestigial empty directory.

### 5. The live cutover is a guarded, one-shot operation

An existing installation holds realms and members in H2. `infra/prod/migrate-keycloak-to-postgres.sh` performs the export → import → verify of realms **with users + credential hashes** (`kc.sh export --users realm_file`), phased and idempotent-by-refusal, never deleting the H2 volume. The sequence (export → deploy the ADR-0123 release → import → verify) and rollback are in `docs/runbooks/keycloak-postgres-migration.md`. This mirrors the verified-backups discipline (ADR-0108): a deliberate, auditable drill, not box surgery.

---

## Consequences

- **Keycloak data is now backed up and restorable** via the same pgBackRest stream + PITR as the app. The DR drill (`compose.drill.yml`) now *also* exercises Keycloak recovery for free, since realms ride `postgres-data`.
- **One fewer moving part:** no separate H2 file, no separate backup story for identity, no `keycloak-data` volume to keep alive across box replacement.
- **Realms now persist in dev** across `docker compose down`; `make dev-reset` (wipes `postgres-data`) is the way to reset them. Previously dev re-imported a pristine realm on every `up`.
- **Boot ordering gains a dependency:** Keycloak now waits on the schema. Captured in compose (prod) and the dev/CI bring-up.

---

## Alternatives considered

- **Separate `keycloak` database in the same instance.** Stronger namespace isolation, still inside the cluster (so still pgBackRest-covered). Rejected as the default because `CREATE DATABASE` is non-transactional and has no `IF NOT EXISTS`, so it cannot ride a goose migration — it would need a separate idempotent shell/init bootstrap for dev/CI/fresh boxes *plus* a manual `createdb` in the prod runbook, i.e. a second bootstrap mechanism for a marginal isolation gain over a schema. The schema reuses the one hook the repo already has everywhere.
- **Dedicated Postgres instance / managed DB (RDS).** Maximum isolation, but it is a whole new piece of infrastructure with its **own** backup story — it would *reopen* the exact "identity store outside the proven backup pipeline" problem this ADR closes, plus new cost and ops surface. Rejected.
- **Switch Keycloak to production mode (`start --optimized`, hostname/HTTPS build).** Out of scope: #291 is about datastore durability, not dev-vs-prod runtime mode. The run mode is unchanged here; changing it is its own decision.
- **Leave H2, back up the volume separately.** A bespoke H2 file backup (cron `cp` + offsite) duplicates the pipeline ADR-0108 already built and verified, with weaker guarantees (no PITR, file-lock races on a live copy). Rejected in favour of riding the proven stream.
