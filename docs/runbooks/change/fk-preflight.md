# ADR-0067 composite-FK preflight

The **read-only pre-apply gate** for [ADR-0067](/architecture/adr/0067-composite-foreign-keys-for-tenant-integrity.md)
(composite `(collective_id, id)` foreign keys for tenant integrity). It answers one question against
live data — *does any row already violate the future composite-FK constraint, and in particular does
any child reference a parent in a **different** collective?* — without touching the schema.

Tool: `tools/fk-preflight` (Go). Run it with `make fk-preflight`.

> **Why this exists.** ADR-0067's migration adds each composite FK with immediate validation, so a
> pre-existing cross-tenant row makes the whole migration **fail and roll back** — the constraint add
> *is* a preflight, but a destructive one run inside the deploy. This tool runs the same check
> non-destructively, ahead of time, so you find and fix violations on your own schedule instead of
> discovering them when a release aborts. It is also the **standing re-check**: data drifts, and
> a restored database may predate the migration, so the gate is meaningful wherever it runs.

---

## What it checks

It **introspects the live schema** for every composite FK of the ADR-0067 shape —
`FOREIGN KEY (collective_id, <parent_col>) REFERENCES <parent>(collective_id, id)` — rather than
reading a hand-maintained list. That makes it drift-proof: tables the ADR named but that were since
retired (e.g. `project_engagements`, `project_tasks`) drop out automatically, and later adopters of
the pattern (the Store spine, #149: `stores` / `store_items`, plus `contractor_cards`) are picked up
for free. After the coverage sweep (see below), this resolves
to **124 relationships** (97 from the original migration + 27 closed by the sweep). Because the tool
reads the catalog rather than a static list, the sweep required **no change to this tool** — it just
found more relationships once the sweep migration applied.

For each relationship it runs two read-only counts:

- **violations** — child rows whose `(collective_id, parent_col)` pair has **no** matching parent
  (orphan *or* cross-tenant). A composite FK would reject every one. `NULL` FK columns are excluded
  (the FKs are `MATCH SIMPLE`, so a NULL stays legal).
- **cross-tenant** — the security-relevant subset: `parent_col` **does** match a parent `id`, but
  that parent lives in a **different** collective. This is the breach the single-column FK silently
  allowed and the composite FK forbids. The `violations` count minus `cross-tenant` is the **orphan**
  count (data hygiene, not a tenant breach).

### Read-only posture

Every statement is a `SELECT`. No DDL, no DML, no `LOCK`, no advisory locks. It runs in autocommit at
the default `READ COMMITTED` isolation and takes only the `ACCESS SHARE` lock any read takes, released
at statement end. **Safe to run against a live database under load, including production.**

---

## When to run

- **Pre-apply gate for ADR-0067.** Before applying the composite-FK migration to any database that
  does not yet have it (a fresh environment, a prod cutover, a restored backup). A non-zero exit means
  there is cross-tenant data the constraint add would reject — fix it first.
- **Before and after the deploy that adds the constraints.** Before: confirm the target DB is clean so the migration
  can't abort mid-deploy. After: confirm the deploy did not introduce a violation (it cannot, once the
  FKs are enforced, but the post-check is cheap, explicit evidence for the release record).
- **Ad hoc**, any time you want a read-only tenant-integrity audit of FK references — it is harmless to
  run repeatedly.

---

## How to run

```bash
make fk-preflight
# or, against another database:
DATABASE_URL=postgres://collective:…@host:5432/collective?sslmode=disable \
  go run ./tools/fk-preflight --json /tmp/fk-preflight-report.json
```

`DATABASE_URL` selects the target (default: the local dev DSN). Flags: `--json <path>` sets the
machine-readable output path (default `fk-preflight-report.json`, gitignored); `--no-json` skips it.

### Exit codes

| Code | Meaning | Action |
|------|---------|--------|
| `0`  | No cross-tenant anomalies (clean, or only orphan noise). | Gate is green — ADR-0067 may apply. Review any orphans first. |
| `1`  | At least one **cross-tenant** anomaly. | **Do not apply ADR-0067.** Investigate the flagged rows (see below) and fix the data before applying. |
| `2`  | Operational error (could not connect/introspect/query). | Check the DB is up and `DATABASE_URL` is right. |

---

## How to read the report

The stdout report leads with a **VERDICT** line — the one signal that decides apply / don't-apply:

- `PASS — 0 violations of any kind` — every relationship is clean.
- `PASS (gate green) — 0 cross-tenant anomalies; N orphan FK rows noted` — no tenant breach, but some
  child rows point at a non-existent parent. The gate still passes; clean up the orphans before apply
  so the migration doesn't reject them.
- `FAIL — N CROSS-TENANT anomalies` — real cross-tenant references exist. **Stop.** The migration
  would abort; more importantly this is data that crosses a tenant boundary.

When there are violations, a per-relationship table follows, one row per affected FK, with
`VIOLATIONS / ORPHAN / CROSS-TENANT` counts (the cross-tenant column is prefixed `***` so it can't be
missed), and beneath it up to **5 sample child-row ids** per relationship for investigation. The full
set — including every clean relationship — is in the JSON report (`fk-preflight-report.json`) for
auditing or diffing across runs.

A clean `PASS` is **meaningful, not vacuous**: the same query shapes, exercised against a synthetic
cross-tenant row, count it correctly (covered by the unit tests on the query builder and by a manual
negative-control run recorded in the ADR-0067 implementation notes).

### If it FAILs

1. Read the sample ids for the flagged relationship from the report.
2. Inspect those child rows and their referenced parents — confirm whether the child's `collective_id`
   or the reference is wrong.
3. Fix the data (correct the `collective_id`, repoint the reference, or delete the stray row) per the
   relationship's intent. Do **not** weaken the ADR to accommodate a real leak.
4. Re-run `make fk-preflight` until it exits `0`, then proceed with the migration.

---

## Lock / downtime analysis (before applying to prod)

Two goose migrations are **operator-gated**; check `goose status` before applying them.

| Migration | Scope |
|---|---|
| `20260529123242_composite_fk_tenant_net.sql` | Original ADR-0067 net: 15 parent `UNIQUE(collective_id,id)` + 101 FK rewrites, across core Phase 2–4 tables (`partners`, `agents`, `workspaces`, `tickets`, `review_threads`, …) |
| `20260705080939_composite_fk_coverage_sweep.sql` | Coverage-sweep extension: 2 new parent `UNIQUE(collective_id,id)` (`integrations`, `skills`) + 27 FK rewrites, across tables shipped after the original migration (Skills IDE bronze/silver/gold, marketplace, `integrations`/adapters, forum `discussion_participants`, per-collective config singletons) |

Both use the **plain, transactional `ADD CONSTRAINT`** path (no `NOT VALID` / `VALIDATE CONSTRAINT`
split) — this is a deliberate ADR-0067 choice ("At current data volume this is the simplest correct
choice… the documented scale path for when a table is too large to validate under `ACCESS EXCLUSIVE`").
What that means for locking, precisely:

- **`ADD CONSTRAINT … UNIQUE (collective_id, id)`** builds a new index and takes an **`ACCESS
  EXCLUSIVE`** lock on that one table for the build's duration — blocks *all* reads and writes on it,
  not just other writers. Cost scales with the table's current row count (an index build is
  effectively a full-table sort).
- **`ADD CONSTRAINT … FOREIGN KEY (collective_id, col) REFERENCES parent (collective_id, id)`**
  (validated immediately, the default) takes a **`SHARE ROW EXCLUSIVE`** lock on *both* the child and
  parent table for the duration of the validation scan. `SHARE ROW EXCLUSIVE` still blocks
  `INSERT`/`UPDATE`/`DELETE` (they need `ROW EXCLUSIVE`, which conflicts) but **not** plain `SELECT`
  (`ACCESS SHARE` is compatible) — so this is a **write-blocking**, not fully read-blocking, window.
  Cost scales with the child table's row count (a full scan to validate every existing row).
- The whole migration runs in **one goose transaction**: every `ADD CONSTRAINT` in it holds its lock
  until the transaction commits, so the total exposure is the **sum** of every statement's cost, not
  the max.

**Risk is asymmetric between the two migrations.** The coverage-sweep tables belong to later
features and are typically small, so on a young installation
both the index builds and the FK validation scans should be sub-second. The
**original migration is the one to check carefully**: `partners`, `agents`, `workspaces`, `tickets`,
`review_threads` etc. are core tables, which on a long-running installation may have grown well
beyond dev-seed volume.

**Before applying either migration to prod:**

1. Run `SELECT relname, n_live_tup FROM pg_stat_user_tables ORDER BY n_live_tup DESC LIMIT 30;` (or
   `\dt+`) to get real row-count estimates for every table either migration touches.
2. For any table in the **thousands+** range, do not run the plain `ADD CONSTRAINT` blind — split it:
   `ALTER TABLE … ADD CONSTRAINT … FOREIGN KEY (…) REFERENCES … NOT VALID;` (near-instant, metadata
   only) followed by `ALTER TABLE … VALIDATE CONSTRAINT …;` in its **own transaction** (`-- +goose NO
   TRANSACTION` in the migration file) — validation then takes only `SHARE UPDATE EXCLUSIVE`, which
   blocks other DDL but **not** normal reads or writes. This is exactly the scale path ADR-0067 already
   names; it just hasn't been needed yet.
3. `UNIQUE` index builds have the equivalent split: `CREATE UNIQUE INDEX CONCURRENTLY … (collective_id,
   id);` (no exclusive lock, but cannot run inside the migration's transaction) then `ALTER TABLE …
   ADD CONSTRAINT … UNIQUE USING INDEX …;` (near-instant attach).
4. If every touched table is small (low thousands or fewer), the plain path is fine and the expected
   prod downtime is **sub-second per statement, low single-digit seconds total** — the same order of
   magnitude as the ~130 ms dev round-trip recorded in the ADR.

This analysis is mechanism-based (how Postgres locks `ADD CONSTRAINT`), not a measurement against a production
database. Step 1 above is the operator's first action, not optional.

---

## Production apply runbook (operator-gated — do not run this from dev)

Applying either composite-FK migration to a production database is **out of scope for any automated
workflow**. On an installation that does not yet have them, the operator runs these steps, in order,
after the row-count check above:

1. **Preflight, read-only, no schema touched:**
   ```bash
   DATABASE_URL=<prod DSN, sslmode=require> go run ./tools/fk-preflight --json /tmp/fk-preflight-prod.json
   ```
   Exit `0` (or `0` with only orphan noise) required before proceeding. Exit `1` → stop, fix the
   flagged cross-tenant data first (see "If it FAILs" above); do **not** apply with known violations.
2. **Row-count check** (see Lock/downtime analysis above) — decide plain vs. `NOT VALID`+`VALIDATE`
   per table based on real prod sizes.
3. **Take a fresh verified backup** per the existing backup runbook (ADR-0108) before any DDL on prod —
   standard practice for any schema change, doubly so for one gating on data cleanliness.
4. **Apply**, table-migrator only (never hand-run SQL against prod):
   ```bash
   DATABASE_URL=<prod DSN> go run ./tools/migrate up
   ```
   If step 2 called for the `NOT VALID` split on any table, that split must be written as its own
   migration file **before** this step (goose migrations are immutable once applied anywhere) — do
   not hand-edit `20260529123242` or `20260705080939` in place.
5. **Re-run the preflight** immediately after — confirms the deploy didn't introduce a violation
   (structurally it cannot once the FKs are live, but this is cheap, explicit evidence for the release
   record) and gives the **updated relationship count** for the record.
