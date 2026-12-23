# ADR-0004: Partner Workspace as core domain concept

## Status

Accepted — 2026-05-19

## Context

The PRD frames Collective as a place where Partners contribute expertise, represented as agents, to a shared collective. The system needs a unit that aggregates one Partner's published surface — their agents, their permissions, their identity-as-publisher within a collective.

Without an explicit unit, the design alternatives are:

- Treat every Partner as a flat identity that "happens to own" some agents.
- Treat agents as top-level entities owned directly by Partners.

Both implicitly answer "who can edit ACLs on what?" with ad-hoc per-resource rules, and neither gives plugin distribution a natural unit of export.

## Decision

The **Partner Workspace** is a first-class domain entity.

- Every Partner owns at least one workspace within a collective.
- A workspace holds agents (`agents.workspace_id`).
- ACLs and role assignments scope to a workspace (`scope_type='workspace', scope_id=workspaces.id`).
- A workspace is the unit of plugin distribution — when a Partner publishes plugins, they publish from a workspace.
- A workspace has a URL slug, used in routes and (later) marketplace endpoints.

Phase 2 enforces one workspace per Partner per collective (see ADR-0017). The constraint is a Phase-2 simplification, not a foundational rule — the schema supports multiple workspaces per Partner.

## Consequences

**Positive:**
- ACL scoping has a single natural unit (workspace), not per-resource bespoke rules.
- Plugin distribution (Wave 2) has a clear export boundary: "publish workspace X".
- Multi-collective: a Partner in two collectives gets one workspace each, with separate identity per ADR-0016.

**Negative:**
- Phase 1 didn't have workspaces; introducing them in Wave 1 C1 required schema migration of existing seeded data.
- Slight cognitive overhead — contributors must understand "Partner" (identity) is distinct from "Workspace" (publishing surface).

## Alternatives considered

- **Partner is the publishing unit (no workspace).** Simpler initially; collapses identity and publishing surface; harder to extend when a Partner ever wants multiple publishing contexts.
- **Agent is the publishing unit (no workspace).** Pushes ACL editing rights to per-agent rules; no natural scope for cross-agent permissions like "edit any agent here" (workspace.co_admin).

## References

- [`overview.md`](../overview.md) §"Cross-cutting Decisions"
- ADR-0016 (Separate Partner row per collective)
- ADR-0017 (One workspace per Partner per collective)
