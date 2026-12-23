# ADR-0043: Role assignment is permission-gated (close the self-grant hole)

**Status:** Accepted
**Implementation:** Done — `/v1/roles/{assign,revoke}` now require `requireCaller` + `requireRoleMgmtAuth`; new `collective_admin:grant` permission seeded onto `collective.admin`; unit tests + E2E (`22-billing-admin-rbac.sh`) assert a non-admin is denied.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

`POST /v1/roles/assign` and `POST /v1/roles/revoke` (the generic RBAC grant
endpoints, ADR-0015) resolved the collective from the caller's token but applied
**no permission check**. Any authenticated Partner could therefore assign
*themselves* any role at any scope — including **`collective.admin`**, the
highest authority in a collective (it owns billing config and, after this slice,
role management). Before this decision this allowed privilege escalation, and
closing it was a prerequisite for surfacing grant/revoke in the admin console (#10).

The platform already gates the *workspace* equivalent: adding a workspace member
(`POST /v1/workspaces/{slug}/members`) requires **`workspace_admin:grant`** at
that workspace. There was simply **no collective-scoped counterpart**, because
`collective.admin` (ADR-0033) was seeded with `billing:*` and nothing else.

## Decision

**Gate `/v1/roles/{assign,revoke}` on the caller's authority over the target
scope**, mirroring the existing workspace member gate.

1. **New permission `collective_admin:grant`** — "grant or revoke another
   Partner's collective-scoped role." It is the collective peer of
   `workspace_admin:grant`. Seeded onto the **`collective.admin`** system role,
   and **explicitly excluded from `workspace.owner`/`workspace.co_admin`**
   (alongside `billing:*`) so owning a workspace never confers collective
   authority.

2. **Scope-aware check** (`requireRoleMgmtAuth`, after `requireCaller`):
   - **collective-scoped grant** → caller needs `collective_admin:grant` at the
     collective.
   - **workspace-scoped grant** → caller needs `workspace_admin:grant` on that
     workspace, **or** is a `collective.admin` (holds `collective_admin:grant`)
     — a collective admin is a role-management **superuser** across its own
     collective.
   - any other `scope_type` → `400`.

   Authorization is checked *after* request validation, so malformed requests
   still get `400`/`404` as before; an unauthenticated caller gets `401`, an
   unauthorized one `403`.

3. **Bootstrap is unaffected.** The founding `collective.admin` (`kai`) is
   seeded in SQL, and each Partner's `workspace.owner` grant is written directly
   by workspace creation — neither flows through these endpoints, so there is no
   chicken-and-egg. A collective provisioned later gets its first
   `collective.admin` from `provision-partner direct --collective-admin`.

## Consequences

- **The escalation hole is closed.** A non-admin self-grant now returns `403`
  and does not take effect (asserted in `22-billing-admin-rbac.sh`).
- **`collective.admin` is now also the role-management authority**, not just
  billing. This is the natural home for it and what the admin-console grant/revoke
  UI (the follow-up slice) will gate on.
- **Test blast radius only.** `W0-tenant-and-rbac.sh` drives these endpoints as
  Kai (seeded `collective.admin`), so its workspace-scope assigns now pass via
  the superuser branch — unchanged behaviour, newly *authorized*. `22`/`29` grant
  as Kai and are unaffected. The registry unit tests gained `401`/`403`/scope
  cases.
- **Seed change ⇒ DB reset** to take effect locally (CI boots a fresh DB each
  run, so it applies automatically).
- **Workspace-scope assignment via the generic endpoint is now gated too** — a
  bonus tightening beyond the urgent collective-scope hole.

## Alternatives considered

- **Reuse `billing:read` as the gate** (the "collective.admin marker" used by
  the admin console's read path, ADR-0042). Rejected: gating a *write* on a
  `:read` permission reads wrong, and role management is a distinct concern from
  billing — it deserves its own verb-grained slug, consistent with
  `workspace_admin:grant`.
- **Gate only the collective scope, leave workspace-scope assignment open.**
  Rejected: it leaves a smaller-but-real hole (self-granting `workspace.co_admin`
  on someone else's workspace) for no saving, and the scope-aware check is barely
  more code.
- **Require authority strictly *at the target scope* (no superuser).** Rejected:
  it breaks the legitimate "a collective admin curates any workspace's roles"
  case and would force a chicken-and-egg in `W0`'s synthetic-scope test.

## References

- ADR-0015 (permission-slug RBAC), ADR-0033 (`collective.admin` + `billing:*`),
  ADR-0042 (admin console — the consumer of this gate's UI follow-up)
- `services/registry/rbac_http.go` (`requireRoleMgmtAuth`), `infra/docker/postgres-init.sql` (seed),
  `tests/e2e/22-billing-admin-rbac.sh` (T22.7a–c)
