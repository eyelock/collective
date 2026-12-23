# ADR-0042: Collective admin console — scope + how web gates `collective.admin`

**Status:** Accepted
**Implementation:** Done — registry `GET /v1/admin/members` (behind `billing:read`, via the existing `aclStore` seam); web `GET /admin` (members + agents + activity + a billing link), the `Collective → Admin` sidebar entry (admin-only), an E2E twin, and the tutorial chapter.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

Phase-3 capability #10 (newly tracked 2026-05-25 in the requirements doc) calls
for a **collective-level admin home** — members, agent oversight, billing, and
activity in one place. Admin surfaces had grown piecemeal: `collective.admin`
gates billing distribution (#67), `/gaps` is collective-wide but ungated, and
there was no single page an administrator lands on.

Two things had to be decided before building, neither of which the existing
surfaces answered:

1. **What does the console *scope*** — and what does it deliberately *not* own?
   The platform already has a partner-scoped Settings page, a billing UI (#67),
   and per-agent analytics (#5/#73). The console must consolidate, not duplicate.
2. **How does the web layer gate it on `collective.admin`?** ADR-0033 created a
   `collective.admin` system role holding `billing:*` and **nothing else** —
   there is no generic `collective:read`/`collective:admin` permission slug, and
   per ADR-0015 handlers check permission *slugs*, never role names. ADR-0037
   then established that services ask the **registry** for RBAC; they never read
   role tables locally. The web session, moreover, carries the collective as a
   **slug**, not the UUID that a `scope_id` permission check would need — so web
   cannot call `/v1/permissions/check` directly.

## Decision

### 1. The console is a read-mostly aggregator that links out, not a rebuild

`GET /admin` consolidates four sections and **delegates** for anything that
already has a home:

| Section | Source | Notes |
|---|---|---|
| **Members** | registry `GET /v1/admin/members` (new) | Every Partner + their *collective-scoped* roles. Workspace roles stay on the per-workspace Members page; membership **tiers** are capability #8, not this. |
| **Agents** | registry `GET /v1/agents` (existing) | Every agent + owner + classification + local/Partner-hosted runtime. Oversight only — management stays per-workspace. |
| **Billing** | a **link** to `/billing/policy` (#67) | Not rebuilt. |
| **Activity** | meter `GET /v1/distribution` (existing) | The live, collective-wide per-Partner interaction rollup. Per-Partner detail links out to `/activity` + `/billing`. |

Only one new backend endpoint was needed (`/v1/admin/members`): no existing
route exposes *all* Partners to an admin — `/v1/workspaces` is
caller-visibility-scoped (public + the caller's own), so it is a leaky proxy for
"everyone in the collective." That endpoint routes through the `aclStore` seam
(`ListCollectiveMembers`), keeping its SQL E2E-owned per ADR-0030.

### 2. `billing:read` *is* the `collective.admin` marker; the gate reflects 200/403

The console is gated by **`billing:read` at collective scope** — today the marker
permission for a `collective.admin` (ADR-0033 grants `billing:*` only to that
role, and it is excluded from the workspace roles). We **reuse** that check
rather than inventing a new permission slug.

- **Registry** enforces it: `/v1/admin/members` calls
  `requirePermission(…, "billing:read", ScopeCollective, cid)` and returns 403
  to non-admins (ADR-0037 — the registry is the authority).
- **Web holds no RBAC logic.** `handleAdmin` calls the members endpoint and
  reflects its result: **403 → a clean 403** rendering an "admins only" notice,
  **200 → the console**. This mirrors the #67 billing UI exactly, and sidesteps
  the slug-vs-UUID problem (the registry resolves `scope_id = cid` internally,
  so web never needs the collective UUID).
- **Sidebar visibility** is a display hint only: the session caches
  `IsCollectiveAdmin`, probed once at login against the same endpoint, so the
  `Collective → Admin` entry shows only to admins without a registry round-trip
  per page. The `/admin` page re-checks server-side regardless — a stale flag
  never grants access.

## Consequences

- **`billing:read` carries semantic weight beyond billing.** It now also gates
  the members endpoint and the console. This is the documented cost of reusing
  the only collective-scoped permission that exists. When a collective gains
  settings beyond billing, a dedicated `collective:*` permission can supersede
  this ADR and `billing:read` narrows back to billing.
- **The console grows by addition.** Mutating admin actions (assign/revoke
  `collective.admin`, suspend an agent) are deliberately out of this first
  slice; they can land as follow-ups behind the same gate without reshaping the
  page.
- **One new registry endpoint, one new seam method.** `ListCollectiveMembers`
  returns collective-scoped roles only; it does not fan out per-workspace.
- **`base.html` + both `main.go`s are edited additively.**

## Alternatives considered

- **A dedicated `collective:admin`/`collective:read` permission slug.** Cleaner
  semantics, but it is exactly the "new RBAC plumbing" the capability's scope
  guards forbid for this slice, and ADR-0033's `collective.admin` role already
  expresses the authority. Deferred to a future ADR if collective settings
  outgrow billing.
- **Gate via `GET /v1/permissions/check` from web.** Rejected: web has the
  collective *slug*, not the UUID `scope_id` the check requires, and reflecting a
  gated endpoint's 200/403 is the established #67 pattern.
- **Reuse `/v1/workspaces` for the members list.** Rejected: it is
  caller-visibility-scoped, so an admin would not see private workspaces of
  others — a silently incomplete member list.
- **Rebuild billing / analytics inside the console.** Rejected outright — link
  to #67 and #5/#73 instead of duplicating them.

## References

- ADR-0015 (permission-slug RBAC), ADR-0033 (`collective.admin` + `billing:*`),
  ADR-0037 (services check RBAC via the registry), ADR-0030 (repository seam),
  ADR-0021 (collective_id from the token, not the URL)
- #67 — the Admin cost-distribution UI whose gating pattern this mirrors
