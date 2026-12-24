# ADR-0015: RBAC schema — code checks permission slugs, never role slugs

## Status

Accepted — 2026-05-22

## Context

Workspace membership in Phase 2 has two roles: `workspace.owner` and `workspace.co_admin`. The simplest implementation embeds the role directly on the membership row:

```sql
workspace_admins (workspace_id, partner_id, role TEXT CHECK (role IN ('owner','co_admin')))
```

…and handler code branches on the role string:

```go
if assignment.Role == "workspace.owner" { /* allow transfer */ }
```

This works for Phase 2, but C1 design review found that it is not a permission model, it's a hardcoded enum. Adding a `viewer` role becomes a schema migration. Letting a Partner have different roles in different collectives (Phase 3 multi-collective) is awkward. Custom collective-defined roles (Phase 3 feature) require a different schema entirely.

The requirement: roles are separate from permissions, a user can hold several roles, and policies are resolved from the combination.

## Decision

Proper RBAC schema from day one, even though Phase 2 UI only exposes two roles.

```
roles            (id, slug, name, collective_id NULL)        -- NULL = system role
permissions      (id, slug, description)                     -- platform constants
role_permissions (role_id, permission_id)
role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
```

- `roles.collective_id IS NULL` → system role available to every collective. Custom per-collective roles (Phase 3) get a non-NULL `collective_id`.
- `(scope_type, scope_id)` lets the same role apply at different scopes: `('workspace', workspace_uuid)` or `('collective', collective_uuid)`.
- `collective_id` denormalised on `role_assignments` for fast tenant-scoped queries.
- Phase 2 seeds two system roles: `workspace.owner` (all permissions) and `workspace.co_admin` (everything except `workspace:transfer`, `workspace:delete`, `workspace_admin:grant`).
- A single `HasPermission(ctx, partnerID, permission, scopeType, scopeID)` function is the only authorisation entry point. **No handler code anywhere checks role slugs — always permission slugs.**

## Consequences

**Positive:**
- Adding a `workspace.viewer` role in Phase 2.5 = one INSERT into `roles`, a few into `role_permissions`. No schema migration, no handler code change.
- A Partner can hold different roles per workspace (and Phase 3, per collective). The schema supports it natively.
- Phase 3 federation: same Partner UUID, different roles per collective, queried with the same `HasPermission` function.
- Single permission-check point makes auditing easy ("show me everywhere we check `workspace:transfer`").

**Negative:**
- More schema surface than a single enum column.
- Slight perf cost: every authorisation is a 3-table join. Acceptable at Phase 2 scale; cache if it ever hurts.
- Junior contributors may be tempted to add `if assignment.Role == "workspace.owner"` shortcuts — code review must catch this.

## Alternatives considered

- **Hardcoded role enum on a join table** (original C1 design). Simple; ships fast; immediately collides with Phase 2.5 / Phase 3 needs; migration debt grows.
- **Casbin or other policy engine.** External DSL for permissions; overkill for ~10 permissions; introduces a runtime dependency.
- **Per-permission boolean columns on assignment row.** Flat and explicit; doesn't allow custom roles; doesn't scale beyond a handful of permissions.

## References

- [`services/registry/rbac.go`](../../../services/registry/rbac.go) — HasPermission
- [`tools/migrate/migrations/00001_baseline.sql`](../../../tools/migrate/migrations/00001_baseline.sql) — roles / permissions / role_permissions / role_assignments
- ADR-0014 (Multi-collective tenant isolation)
