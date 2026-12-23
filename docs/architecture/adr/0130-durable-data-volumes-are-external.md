# ADR-0130 — Durable data volumes are `external`; compose never recreates durable data

**Status:** Accepted
**Implementation:** Implemented (PR #292)
**Date:** 2026-06-24
**Amends:** ADR-0112 (replaces its persistent-data mechanism — bind via the data-volume overlay's `driver_opts` — with `external: true` volumes created out-of-band; the overlay is retained but thinned)
**Relates:** ADR-0108 (verified backups — the Postgres data this protects), ADR-0123 (Keycloak now rides `postgres-data`, so this guards every member login too), ADR-0076 (the prod compose stack), ADR-0107 (deploy-time self-heal, the pattern the volume-ensure step follows)
**Closes:** #292

---

## Context

A bare `docker compose up` without the overlay (recreating only the gateway) prints:

```
Volume "collective-prod_postgres-data" exists but doesn't match configuration in compose file. Recreate (data will be lost)?
```

Answering "no" keeps the data, but the prompt exposes a silent hazard. The two volumes named hold **all Postgres data** and (since ADR-0123) **all Keycloak member accounts + password credentials**. A future *interactive* `docker compose up`, or any tool that answers `yes`/passes `--force`, would **recreate the volume = total data loss.**

The drift is not a stale line in a file — it is a **base-vs-overlay mismatch that only bites when the overlay is omitted:**

- On the box the durable volumes are **bind-mounted** to the EBS data volume — `driver_opts: {type: none, o: bind, device: /mnt/collective-data/<vol>}` — because the box always layers `compose.data-volume.yml` (ADR-0112 P2), wired in by cloud-init → `autoupdate.sh` → `deploy.sh` via `COLLECTIVE_COMPOSE_OVERLAY`.
- The **base** `compose.yml` declares `postgres-data:` as a *plain* Docker-managed volume (no `driver_opts`) — it must, because local acceptance has no EBS volume.
- Every **scripted** path (`deploy.sh`, `restore.sh`, `provision-verify.sh`, `autoupdate.sh`) layers the overlay, so the rendered config carries the bind opts and matches the live volume → no prompt.
- A **manual** `docker compose up` that forgets the overlay renders the plain declaration, which **mismatches** the live bind-mounted volume → the recreate prompt.

So the scripted paths were already safe; the landmine is any ad-hoc `docker compose` on the box without the overlay. (The Keycloak half of #292 is moot post-ADR-0123 — Keycloak rides `postgres-data` now, no separate volume.)

A reconciliation that merely "matches the files" cannot fix this, for two reasons. (1) The base file must stay plain for acceptance, so it *intrinsically* mismatches the live bind volume on a bare invocation. (2) The fix must not touch the cloud-init template: re-rendering `user_data` forces a **box replace** (the `compose.data-volume.yml` header already calls this out). The guard has to live in the shipped compose/deploy files, which `autoupdate` delivers with no Terraform churn.

## Decision

**Declare the durable volumes `external: true` in the base `compose.yml`, with an explicit `name:`.** `external` is Docker's canonical mechanism for "this data is irreplaceable — compose may never create, recreate, or delete it." The recreate prompt then **cannot fire in any invocation**, overlay or not, and a `--force`/`yes` cannot wipe the volume either. This directly satisfies both asks in #292 (the prompt is gone *and* a deploy can never recreate the data).

```yaml
volumes:
  postgres-data:
    external: true
    name: collective-prod_postgres-data
  caddy-data:
    external: true
    name: collective-prod_caddy-data
  caddy-config:
    external: true
    name: collective-prod_caddy-config
  postgres-run:        # transient socket — stays compose-managed
  pgbackrest-spool:    # transient WAL spool — stays compose-managed
```

The explicit `name:` is **mandatory, not cosmetic.** An external volume with no `name:` resolves to the **bare key** (`postgres-data`), *not* the project-prefixed `collective-prod_postgres-data` that actually exists on the box — verified empirically against compose v2.31. Pinning the name to the live volume is what lets compose adopt the existing data instead of looking for a volume that isn't there.

Because `external` and `driver_opts` are mutually exclusive (an external volume is created out-of-band; compose only looks it up by name), the **bind to the EBS data volume moves out of the overlay** and into volume-*create* time:

- **`infra/prod/ensure-data-volumes.sh`** (new) creates the three volumes idempotently before the rollout. On a **data-volume box** (detected by `compose.data-volume.yml` being in `COLLECTIVE_COMPOSE_OVERLAY`, matching cloud-init's `data_volume_enabled`) it bind-mounts each to `/mnt/collective-data/<vol>` so data survives box replacement; elsewhere it makes a plain local volume. On an **existing box the volumes already exist, so it is a pure no-op that never touches data.** It refuses to create a bind volume if the data mount isn't actually mounted, rather than silently landing durable data on the root disk.
- **`deploy.sh`** and **`restore.sh`** call it before the first compose command that mounts a durable volume (deploy: before `migrate`/`up`; restore: before the first `pgbackrest` run on a fresh DR box).

The **data-volume overlay is retained but thinned** — it must stay a valid file because cloud-init bakes its path into `COLLECTIVE_COMPOSE_OVERLAY`, and removing that reference would re-render `user_data` and force a box replace. It now just re-asserts the durable set as `external` (a no-op relative to the base) so a data-volume box's rendered config documents the EBS-backed set in one place.

**Local acceptance keeps compose-managed volumes** by flipping them back in `compose.acceptance.yml`:

```yaml
volumes:
  postgres-data:  { external: false }
  caddy-data:     { external: false }
  caddy-config:   { external: false }
```

so the e2e run still auto-creates them on `up` and drops them on `down -v` — a fresh, disposable DB per run, no pre-create dance. (Acceptance never layers the data-volume overlay, has no EBS volume, and the base's pinned `name:` keeps them at `collective-prod_<vol>` — exactly what `down -v` removes.)

## Consequences

- **The #292 landmine is closed.** A bare `docker compose up` on the box no longer prompts to recreate the durable volumes — they are external, adopted by name, never recreated. An interactive `yes` or a `--force` cannot wipe them.
- **The existing box migrates with zero data movement.** The first post-fix deploy ships the new `compose.yml` + `deploy.sh` + `ensure-data-volumes.sh` via `autoupdate`; the ensure step is a no-op (volumes present), and `up` adopts the existing `collective-prod_postgres-data` as external. Confirmed in a local simulation: a previously compose-managed volume (with the `com.docker.compose.*` labels) is adopted as external by name with no prompt, no recreate, and the data marker intact. **No cloud-init / Terraform change → no box replace.**
- **Fresh-box bring-up gains an explicit step.** A from-scratch data-volume box now needs `ensure-data-volumes.sh` to have run before the first `up` (deploy.sh/restore.sh do this); the volume no longer auto-materializes from the overlay's `driver_opts`. This is the deliberate trade: explicit creation is the price of compose never being allowed to touch the data.
- **The bind mapping has one home.** The `<vol> → /mnt/collective-data/<vol>` mapping moved from the overlay's `driver_opts` to `ensure-data-volumes.sh`; the volume **names** are pinned in both `compose.yml` and the ensure script (linked by the `collective-prod` project constant), with cross-referencing comments.
- **Acceptance is unchanged in behaviour** — managed volumes, `down -v` still cleans up.

## Alternatives considered

- **Operational guard only** (run scripted `docker compose` with stdin from `/dev/null` so the prompt always auto-answers "no"; ship a box wrapper that always layers the overlay; document "never run bare `docker compose`"). Lighter and touches no compose model — but a raw manual `docker compose up` could still hit the prompt, and it relies on humans using the wrapper. Rejected: it doesn't make recreation *impossible*, which is the explicit ask.
- **Bake the bind opts into the base file.** Impossible portably — the base must stay plain for acceptance, and compose has no conditional to switch on "is this the box".
- **Recreate cloud-init to pre-create the volumes there.** Re-renders `user_data` → forces a box replace. Off the table; the whole point is no Terraform churn.
