# ADR-0014: Multi-collective tenant isolation in code from Phase 2

## Status

Accepted — 2026-05-22

## Context

Phase 1 shipped with a `collective_id` claim in the JWT (`"c0"` for every seeded persona) but **no schema column or middleware enforcing it**. Tables had no `collective_id`; queries had no scoping; the claim was theatre.

Phase 2's workspace work raised the question: should multi-collective scoping be modelled in code now, or deferred to Phase 3 along with the actual multi-tenant deployment? The original Phase 2 plan listed it as a *design-only deliverable* — write the spec, defer implementation.

The C1 (workspace management) design review established that workspaces can't be designed correctly without `collective_id` in the schema, because workspace slug uniqueness, ACL scoping, and RBAC scoping all need it. Deferring would mean every Phase 2 table ships missing tenant scope, and we pay a destructive migration in Phase 3.

## Decision

**Promote multi-collective tenant isolation from "design-only" to a real Wave 0 deliverable** that lands before any Phase 2 capability.

- New `collectives` table seeded with `c0`. Fixed UUID so tests can reference it directly.
- `collective_id` column added (NOT NULL, FK → collectives) to every tenant-scoped table: partners, agents, agent_acls, outbox_events, interactions, usage_aggregates, questions, notifications.
- Operational-state tables (`meter_checkpoint`, `notifier_checkpoint`) keep no `collective_id` — they're not tenant data.
- UNIQUE constraints rewritten to be collective-scoped (e.g. `(collective_id, slug)` for workspaces, `(collective_id, username)` for partners).
- Middleware in every JWT-validating service extracts `collective_id` from the JWT, resolves slug→UUID via a small in-memory cache, and stores in request context.
- Internal services (registry, meter, notifier) accept `?collective_id=<slug>` as a query param; the gateway/concierge pass it from JWT-extracted state. **No JWT validation inside internal services** — they trust local-network callers in Phase 2; the gateway has already validated the JWT. Service-to-service authentication is addressed by later ADRs.
- All SQL queries that touch tenant tables filter by `collective_id`. Cross-collective access returns **404, not 403** — no existence leak across tenants.
- `collective_id` never appears in URLs. Phase 3 will identify the collective via deployment hostname (e.g. `community.collectives.org`); JWT inside resolves to the matching collective row. See ADR-0021.

## Consequences

**Positive:**
- Every Phase 2 table ships with tenant scope from day one. No destructive migration in Phase 3.
- The "two Partners with the same username in different collectives" case works without code changes — schema enforces `UNIQUE (collective_id, username)`.
- HasPermission (ADR-0015) joins are naturally tenant-scoped via the denormalised `collective_id` on `role_assignments`.

**Negative:**
- Every SQL site needs the scope clause; we added 30+ touch points in one go to avoid drift.
- Cross-tenant tests can't easily exercise the rejection path in shell E2E (forging a different `collective_id` requires Keycloak admin). Covered by unit tests in gateway/auth instead.

## Alternatives considered

- **Defer to Phase 3 as originally planned.** Pays a destructive migration of every Phase 2 table when multi-collective lands. Rejected at C1 design review.
- **Add `collective_id` only to new Phase 2 tables.** Existing tables (partners, agents) would still be unscoped; their constraints (e.g. unique username) wouldn't accommodate multiple collectives. Half-measures cost more than the full migration.
- **Schema-per-collective.** Physical tenancy via separate Postgres schemas. Massively more operational complexity; rejected as premature.

## References

- [`tools/migrate/migrations/00001_baseline.sql`](../../../tools/migrate/migrations/00001_baseline.sql) — collectives table + collective_id columns
- [`services/registry/collectives_store.go`](../../../services/registry/collectives_store.go) — in-memory cache
- ADR-0015 (RBAC schema)
- ADR-0016 (Separate Partner row per collective)
- ADR-0021 (collective_id never in URLs)
- PRD NFR8
