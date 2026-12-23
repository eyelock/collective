# ADR-0067: Composite foreign keys for tenant integrity

**Status:** Proposed
**Implementation:** Built + verified on a throwaway DB — applies cleanly, full down/up rollback works, and a cross-tenant negative test is rejected while a same-tenant control succeeds. Migration: `tools/migrate/migrations/20260529123242_composite_fk_tenant_net.sql`; regression test in `tests/e2e/W0-tenant-and-rbac.sh` (W0.12–W0.13). A standalone **read-only preflight** gate exists at `tools/fk-preflight` (`make fk-preflight`, runbook `docs/runbooks/change/fk-preflight.md`): it introspects the live schema for the in-scope composite FKs and reports any child row that would violate the constraint, exiting non-zero on cross-tenant anomalies — the clean-real-data check below, runnable ahead of any apply. Because the tool introspects `pg_catalog` rather than a hand-maintained table list, it is drift-proof by construction and needed **no code change** for the coverage sweep below. First live run against dev (2026-06-05, 97 relationships): clean, 0 violations, 0 cross-tenant.
**Coverage sweep (2026-07-05):** ~30 tenant-scoped tables shipped between the original migration and 2026-07-04 (Skills IDE bronze/silver/gold, the skill/plugin marketplace, `integrations` + its adapters, forum `discussion_participants`, per-collective config singletons). A live-schema audit found 27 FKs across 14 of those tables still on the pre-ADR-0067 single-column shape, plus two new referenced parents (`integrations`, `skills`) missing the `UNIQUE(collective_id, id)` covering index. Closed in `tools/migrate/migrations/20260705080939_composite_fk_coverage_sweep.sql` (same mechanics: transactional `ADD CONSTRAINT`, `ON DELETE` preserved verbatim, `MATCH SIMPLE`). Post-sweep preflight run against dev (2026-07-05): **124 relationships, clean, 0 violations, 0 cross-tenant.** Status moves to **Accepted** once an installation has applied it after a clean preflight.
**Date:** 2026-05-29
**Supersedes:** —
**Superseded by:** —

## Context

ADR-0014 chose to model multi-collective tenant isolation **in application code**: every tenant-scoped table carries a denormalised `collective_id`, and every SQL site filters by it. That decision was right and is not in question here. But ADR-0014's own "Negative" consequence names the standing risk:

> *"Every SQL site needs the scope clause; we added 30+ touch points in one go to avoid drift."*

That was 30+ touch points at Phase 2. A `refactor/db` appraisal (2026-05-29) counted **~600 query call sites across ~25 hand-written `*_store.go` files** in registry, gateway, notifier, and meter. Tenant scoping was uniform **by convention**, checked by an advisory grep-based agent (`security-audit`), with no structural backstop. The failure mode was silent: one forgotten `WHERE collective_id = $1`, or one handler that writes the wrong `collective_id`, would leak or mislink across collectives without the database stopping it.

The schema made this worse than it needed to be in one specific way. **Every foreign key was single-column, referencing the parent's `id` (a UUID PK) alone.** A child row carried its own denormalised `collective_id`, but that column was *not* tied to the parent it referenced. So before this change this was structurally legal:

```
agent_acls.collective_id = <collective A>
agent_acls.agent_id      -> agents.id of an agent in <collective B>   -- passes every FK check
```

UUIDs make accidental *collision* impossible, but they do nothing to enforce *logical consistency* between a child's tenant and its parent's tenant. That consistency is assumed by every tenant-scoped join in the system — including the RBAC `HasPermission` joins ADR-0014 and ADR-0015 rely on.

This ADR adds a **declarative, schema-level backstop** under the existing in-code model. It does not change how the application scopes queries.

## Decision

**Make every foreign key between two tables that each carry `collective_id` composite on `(collective_id, id)`, so a child can never reference a parent in a different collective.** The database, not convention, enforces tenant-consistent relationships.

Scope (verified against the live migrated schema via `information_schema`, then built and round-trip-tested on a throwaway DB):

1. **Add `UNIQUE (collective_id, id)` to the 15 referenced tenant-parent tables** — `agents`, `partners`, `workspaces`, `projects`, `project_tasks`, `project_engagements`, `review_threads`, `consultancy_intent`, `consultancy_engagements`, `discussions`, `discussion_messages`, `forums`, `network_membership`, `plugins`, `tickets`. Each is a cheap unique index (a superset of the existing PK on `id`) and doubles as a covering index for tenant-scoped point lookups. The PK on `id` stays. (`roles` is **excluded** — see Exceptions.)

2. **Rewrite the 101 child FKs whose child already carries `collective_id`** from `FOREIGN KEY (parent_col) REFERENCES parent(id)` to `FOREIGN KEY (collective_id, parent_col) REFERENCES parent(collective_id, id)`. **Each FK preserves its existing `ON DELETE` behaviour** (CASCADE / SET NULL / default) verbatim — this migration changes *which columns* the FK spans, never its delete semantics. Composite FKs use the default `MATCH SIMPLE`, so a row with a NULL in either FK column is skipped — preserving today's optional-FK semantics (e.g. `agents.plugin_id`, `project_deliverables.task_id`). **101 composite FKs** result. Because every rewritten row already carries `collective_id`, existing INSERTs are unaffected — this stays a pure schema change.

3. **Single-parent leaf tables** (`partner_tokens`, `workspace_keys`, `role_permissions`) are out of scope: they reach their tenant through exactly one parent edge, so there is no second edge to be inconsistent with.

4. **The `collective_id → collectives(id)` anchor FKs are unchanged here.** Their `ON DELETE` policy (today 53 of 54 are `NO ACTION`, so there is no tenant-teardown path) is a separate decision, deferred — see "Out of scope".

5. **The application layer does not change.** ADR-0014's in-code scoping remains the *primary* control and the source of 404-not-403 semantics. Composite FKs are defence in depth: they catch the bug ADR-0014's convention can't, but they are not a substitute for the `WHERE` clause (a missing clause still over-returns *within* a tenant; the FK net is about cross-tenant *references*, not row visibility — that distinction is why RLS, not FKs, would be the read-path equivalent; see Alternatives).

### Exceptions (found by the preflight)

- **`roles` is excluded as a composite-FK target.** `roles.collective_id` is *nullable*: `NULL` denotes a **system role shared across every collective** (ADR-0015's `uniq_roles_system_slug`). A composite FK would reject every assignment to a system role — the preflight found exactly 6 such `role_assignments` rows in seed data, all legitimate system-role references, zero real leaks. So `role_assignments.role_id` and `role_permissions.role_id` **stay single-column**; their tenant-consistency stays app-enforced, which is correct because the reference is *intentionally* cross-tenant. (Materialising system roles per-collective would let composite FKs apply but re-opens ADR-0015 — rejected.)
- **`inbound_messages`** also has a nullable `collective_id` (messages can arrive before a collective is resolved). It is a *child* only, harmless under `MATCH SIMPLE`; left in scope.

### Migration mechanics

- A new forward-only goose migration per ADR-0053 (`make migrate-create NAME=composite_fk_tenant_net`). **The `00001_baseline` is never edited.**
- **Preflight, fail-loud:** before adding any composite FK, a validation query asserts that no existing child row disagrees with its parent's `collective_id`. If the convention has already leaked, the migration aborts and the data is fixed first — we do not paper over an existing violation.
- **Plain transactional `ADD CONSTRAINT` (validated immediately).** goose wraps the migration in one transaction, so it applies atomically and a pre-existing cross-tenant row makes the whole thing fail and roll back — the constraint add *is* the preflight. At current data volume this is the simplest correct choice (the full migration validated in ~130 ms on the throwaway). The `ADD ... NOT VALID` + `VALIDATE CONSTRAINT`-in-a-separate-transaction pattern (with `-- +goose NO TRANSACTION`) is the documented scale path for when a table is too large to validate under `ACCESS EXCLUSIVE`.
- Authoritative constraint names (Postgres default `<table>_<col>_fkey`) and the exact FK inventory are read from `information_schema` against a migrated database — not from the regex parser used for planning.

## Consequences

**Positive:**
- Cross-tenant references across the rewritten foreign keys become **structurally impossible**, not merely conventionally avoided. The class of bug ADR-0014 flagged as its standing risk is closed at the schema layer.
- The denormalised `collective_id` that ADR-0014 introduced becomes **self-consistent by construction** — the RBAC joins that trust it are now safe to trust.
- The new `(collective_id, id)` unique indexes are useful covering indexes for the dominant access pattern (tenant-scoped lookup by id).
- No application code changes; no behavioural change for correct callers; fully backward compatible.

**Negative:**
- A large, mechanical migration: ~14 unique constraints and ~100 FK rewrites. Most of the risk is in getting `ON DELETE` preservation and constraint names exactly right — mitigated by introspection-driven generation and the preflight check.
- A second unique index per parent table (`id` PK **and** `(collective_id, id)`). Minor storage/write cost; acceptable and partly repaid as a covering index.
- Does **not** address read-path over-return (a forgotten `WHERE` within a tenant) — that is RLS's job, explicitly not adopted here.

## Alternatives considered

- **Status quo (convention only).** Zero churn, but leaves the silent cross-tenant-reference failure mode open under ~600 hand-written call sites. Rejected: this ADR exists because the appraisal judged that gap worth closing.
- **Postgres Row-Level Security.** The read/write equivalent backstop — the database refuses to *return* another tenant's rows even when a query forgets the clause. Strictly stronger than composite FKs for the visibility failure mode, but **XL churn** (a session GUC set per transaction across ~600 sites, a non-owner DB role, pool plumbing) and it partially reverses ADR-0014's deliberate in-code direction. Rejected for now as disproportionate; composite FKs are the cheaper, ADR-0014-compatible move that closes the *referential* half of the problem. RLS remains available as a future ADR if read-path leakage becomes a live concern.
- **Schema-per-collective (physical tenancy).** Already considered and rejected as premature in ADR-0014. Unchanged.
- **Enforcement triggers** instead of FKs. A `BEFORE INSERT/UPDATE` trigger comparing child and parent `collective_id`. Strictly worse than a declarative composite FK: slower, not visible to the planner, harder to reason about, and easy to disable. Rejected.

## References

- ADR-0014 (multi-collective tenant isolation in code) — the model this complements
- ADR-0015 (RBAC schema) and ADR-0019 (ACL audit snapshots) — the `security-audit` invariants
- ADR-0053 (database migrations with goose) — migration mechanics, never-edit-baseline
- `tools/migrate/migrations/20260529123242_composite_fk_tenant_net.sql` — the migration; `tests/e2e/W0-tenant-and-rbac.sh` W0.12–W0.13 — the regression test
- `tools/migrate/migrations/20260705080939_composite_fk_coverage_sweep.sql` — the 2026-07-05 coverage-sweep extension (27 FK rewrites + 2 new parent unique indexes)
- `docs/runbooks/change/fk-preflight.md` — preflight usage, lock/downtime analysis, and the operator-gated prod apply runbook
- `refactor/db` data-model appraisal, 2026-05-29 (FK topology, ~600 call-site count)
- PRD NFR8 (tenant isolation)
