# ADR-0017: One workspace per Partner per collective (Phase 2 constraint)

## Status

Accepted — 2026-05-22

## Context

ADR-0004 made the Partner Workspace a first-class entity. The next question: how many workspaces can a Partner own within a single collective?

Use cases that *suggest* multiple:

- Work vs personal contexts.
- Per-project or per-client separation for consultants.
- Draft vs published.

Use cases that don't need multiple:

- Most everyday Partners — one publishing surface is enough.
- The Phase 2 plug-in distribution model (a workspace publishes plugins; if a Partner has multiple workspaces, the marketplace gets more confusing).

The schema in itself doesn't *require* one — `agents.workspace_id` is just an FK. The question is the constraint.

## Decision

**Phase 2 enforces one workspace per Partner per collective.**

- The constraint lives in code (`handleCreateWorkspace` precheck returns 409 if the caller already owns one), not in the schema.
- The schema (`agents.workspace_id`, `role_assignments(scope_type='workspace', scope_id)`) already supports multiple per Partner if/when we lift this.
- Lifting the limit later is a small code change (remove the precheck) plus UI work (workspace switcher, "create another" affordance).

## Consequences

**Positive:**
- Simplest mental model — "your workspace" = "your agents."
- No need to pick which workspace a new agent belongs to (there's only one).
- The plugin marketplace concept maps cleanly to "Partner X's workspace publishes these plugins."

**Negative:**
- Partners who'd benefit from separation (work/personal, per-client) can't have it in Phase 2.
- The URL pattern `/workspaces/{slug}` carries a `kai` slug for Kai's only workspace — slightly redundant since Kai-the-caller is already known from the JWT. Worth doing later as a UX polish (the "/workspace" caller-scoped form), not now.

## Alternatives considered

- **Unlimited from day one.** More flexibility; introduces "pick a workspace" UX work in Phase 2 before there's a clear need.
- **Schema-level UNIQUE (collective_id, owner_partner) on workspaces.** Hard-codes the limit in DDL; reversing it later requires a migration. The current "code constraint" approach reverses with one line.

## References

- [`services/registry/workspaces.go`](../../../services/registry/workspaces.go) — handleCreateWorkspace precheck
- ADR-0004 (Partner Workspace as core domain concept)
