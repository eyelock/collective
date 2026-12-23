# Keycloak H2 → Postgres migration (ADR-0123)

One-time cutover that moves the deployed Keycloak off its embedded **H2** file
store (the `keycloak-data` volume, backed up by nothing) onto the app **Postgres**
cluster, in a dedicated `keycloak` schema — so realms **and**, since ADR-0121,
every invited member's account + password credential ride the same pgBackRest
stream + PITR as the app (ADR-0108).

This is an **operational drill**, run by hand on the box, not part of a deploy.
It touches live member credentials, so it is phased and guarded. The script
`infra/prod/migrate-keycloak-to-postgres.sh` does the mechanics; this runbook
owns the sequence, the decisions, and rollback.

> **Fresh boxes need none of this.** A box provisioned on a release that already
> carries ADR-0123 comes up Postgres-backed and empty, and gets its realms the
> normal way (`gen-realms.sh` + the realm-import overlay, then `provision-partner
> realm-init`). This runbook is only for a box that already accumulated realms +
> members in H2.

---

## What changes

| | Before | After (ADR-0123) |
|---|---|---|
| Keycloak datastore | embedded H2 in `keycloak-data` volume | `keycloak` schema in the `collective` Postgres DB |
| Backed up? | **No** | **Yes** — rides pgBackRest base-backups + WAL/PITR |
| Survives box replace / DR restore? | only if the volume survived | yes — restored with `postgres-data` |
| New secret? | — | none (`KC_DB_PASSWORD` reuses `POSTGRES_PASSWORD`) |

The schema itself is created by a goose migration (`20260622090000_keycloak_schema.sql`)
that runs in the deploy's migrate one-shot — you do **not** create it by hand.

---

## Preconditions

- A **green, recent pgBackRest backup** (`docs/runbooks/data/backups.md`). This is your
  safety net: the whole cutover writes only the new `keycloak` schema; Postgres
  itself is recoverable if anything goes wrong.
- The release you are about to deploy carries ADR-0123 (this compose + migration).
- A **maintenance window**: the export phase stops Keycloak, so member logins are
  briefly down. The sequence below loses **no** registrations (the export is the
  last H2 state and nothing can register while Keycloak is down).
- You can reach the box and run `docker` as the deploy user.

---

## The sequence (recommended — no lost registrations)

Run on the box. The script defaults match the prod compose project
(`collective-prod`); override with the `COLLECTIVE_*` env vars in its header if
your names differ. **Dry-run first** to see what each phase will do:

```bash
cd /opt/collective
./migrate-keycloak-to-postgres.sh export --dry-run
```

### 1. Export the current H2 state

```bash
./migrate-keycloak-to-postgres.sh export
```

Stops the running Keycloak (releasing the H2 file lock), runs a throwaway
exporter against the `keycloak-data` volume, and writes every realm **with its
users + credential hashes** (`kc.sh export --users realm_file`) to
`/var/lib/collective/keycloak-h2-export`. Member logins are now down until step 3.

> Re-running export refuses to overwrite a non-empty dump unless you pass
> `--force`, so a stale export can never be silently re-imported.

### 2. Deploy the ADR-0123 release

Trigger the release the normal way (`docs/runbooks/change/deploy-and-rollback.md` —
e.g. bump `DESIRED_VERSION` in SSM, or run `deploy.sh <tag>`). The deploy's
migrate one-shot creates the `keycloak` schema; Keycloak comes up Postgres-backed
but **empty** (no realms yet — that is expected, step 3 fills it).

### 3. Import into Postgres and verify

```bash
./migrate-keycloak-to-postgres.sh import
docker compose -f /opt/collective/compose.yml --env-file /etc/collective/env up -d keycloak
./migrate-keycloak-to-postgres.sh verify
```

`import` loads the dump into the `keycloak` schema (asserting the schema exists
first, so it is safe even if run before the release's migrate). It **refuses to
re-import** over existing non-master realms unless you pass `--force`. The
restart makes the stack's Keycloak serve from Postgres; `verify` confirms the
realms + `user_entity` rows landed.

> `all` runs export → import → verify back-to-back. Use it only for the
> *pre-load* variant (load Postgres while the box is still on the pre-ADR-0123
> release, then deploy) — it does **not** restart Keycloak for you.

### 4. Member-login smoke

Confirm a real member can authenticate end-to-end (web login, or the deploy's
verify gate). Don't proceed to retirement until a member login actually works on
the Postgres-backed Keycloak.

### 5. Retire the H2 volume

Once logins are verified on Postgres, the old `keycloak-data` volume is dead
weight (compose no longer references it — ADR-0123). Keep it a few days as a
fallback, then prune:

```bash
docker volume rm collective-prod_keycloak-data        # only after logins are verified
rm -rf /var/lib/collective/keycloak-h2-export         # the intermediate dump
```

---

## Rollback

The cutover writes **only** the `keycloak` schema; it never touches H2. To roll
back before retiring the volume:

1. `deploy.sh --rollback <previous-tag>` — the pre-ADR-0123 compose re-mounts the
   still-present `keycloak-data` volume, and Keycloak serves from H2 again exactly
   as before. (Docker never deleted the named volume.)
2. The `keycloak` schema in Postgres is harmless to leave; a later retry re-imports
   into it (`import --force`).

If you have already retired the volume and need to recover, restore Postgres from
pgBackRest (`docs/runbooks/data/backups.md`) — which is the entire point of this change:
Keycloak data is now in the backup.

---

## Notes

- **Why a schema, not a separate database:** `CREATE SCHEMA IF NOT EXISTS` rides a
  goose migration (the one Postgres-bootstrap hook used in dev/CI/e2e/every
  deploy); `CREATE DATABASE` cannot (non-transactional, no `IF NOT EXISTS`). See
  ADR-0123 § Alternatives.
- **The DR drill** (`compose.drill.yml`) now also proves Keycloak recovery, since
  realms ride `postgres-data` — a restore brings them back with the app DB.
- **Per box:** Keycloak/Postgres are per-installation (collectives c0/c1/… share
  one cluster), so this migration is per box. Each box with H2 history runs it once.
