# ADR-0005: Workspace data lives in Collective storage

## Status

Accepted — 2026-05-19

## Context

Partner Workspaces aggregate identity, agents, ACLs, and operational state. We need to decide whether this data lives:

- **Platform-side** — in Collective's Postgres, secured and operated by the platform.
- **Partner-side** — in storage controlled by each Partner (Partner-hosted environments).
- **Hybrid** — metadata platform-side, payload Partner-side.

PRD requirements include encryption at rest (NFR6), per-collective isolation (NFR8), and predictable performance (NFR1). Phase 2 also needs Partner-hosted environments deferred to Phase 3.

## Decision

**Workspace data lives in Collective storage** during Phase 1 and Phase 2.

- All workspaces, agents, ACLs, role assignments, interaction history, and notifications are in the Collective's Postgres.
- Encryption at rest is a deployment-time concern (Postgres-level) per NFR6.
- Per-collective isolation is enforced at the schema layer via `collective_id` columns + middleware (see ADR-0014).
- Partner-hosted environments are deferred to Phase 3, where they would carry **agent execution** off-platform (downloadable plugins, see ADR-0024) but the workspace **metadata** remains Collective-side.

## Consequences

**Positive:**
- Single source of truth for ACL resolution; the gateway's hot-path doesn't fan out to Partner systems.
- NFR1 (<200ms p95) is achievable with one local Postgres roundtrip.
- Audit trail is centralised — `acl_changes`, `interactions`, `outbox_events` all queryable in one place.

**Negative:**
- Trust requirement: Partners must trust Collective to hold their workspace metadata.
- Migration off-platform (if a Partner leaves) requires explicit export, not just unlinking a connection.

## Alternatives considered

- **Partner-hosted from day one.** Better trust story; impossible to hit NFR1 with cross-network ACL lookups; defers all platform value.
- **Hybrid (metadata platform, data Partner).** Splits the failure modes; doubles operational complexity; not justified in Phase 2.

## References

- ADR-0014 (Multi-collective tenant isolation in code)
- ADR-0024 (Build on YNH for plugin distribution)
- PRD NFR1, NFR6, NFR8
