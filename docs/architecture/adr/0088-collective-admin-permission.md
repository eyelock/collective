# ADR-0088: `collective:admin` — the admin surface gets its own permission

**Status:** Accepted
**Implementation:** Shipped with this ADR
**Date:** 2026-06-06
**Builds on:** ADR-0015 (permission slugs, not role names), ADR-0033 (billing:* and the collective.admin role), ADR-0042 (admin console gated on billing:read), ADR-0043 (role assignment is permission-gated), ADR-0037 (services ask the registry)
**Amends:** ADR-0042 **in part** — the console's gate permission; the console's scope and the web's reflect-the-403 pattern stand

## Context

ADR-0033 created the `collective.admin` role carrying `billing:read` +
`billing:configure` — at the time the only collective-scoped permissions.
When the admin console arrived (ADR-0042) it needed a collective-scoped gate
and **borrowed** `billing:read`, documenting the debt explicitly: *"today
'can read billing' == 'is a collective admin'… when collectives gain settings,
a dedicated `collective:*` permission can supersede this."*

The 2026-06-06 authorization audit (P1.4) found the borrow had spread into a
pattern: the registry's `adminGate` (members / channels / audit reads), the
registry's `isAdminInCollective` (member-visibility filtering, profile edits,
the public-profile toggle), and — indirectly — every web surface that reflects
those endpoints' 200/403. Meanwhile the same audit's P0 traced real drift to
exactly this kind of semantic overload: where no honest permission exists,
call sites improvise (the gateway's deleted local-SQL `IsCollectiveAdmin`).
`integration:manage` (ADR-0086) already broke one piece off; this ADR finishes
the job.

## Decision

### 1. A dedicated permission, granted to the existing role

A migration adds the `collective:admin` slug ("Access the collective admin
console and collective-wide administrative reads") and grants it to the
`collective.admin` system role (collective_id NULL), following the
`integration:manage` migration's shape. No role changes, no new role: every
existing admin keeps working because the **role** is unchanged — only the
slug the gates check is now honest.

### 2. Call sites re-point by what they actually guard

| Call site | Guards | Now checks |
|---|---|---|
| registry `adminGate` (admin members / channels / audit) | the admin console | `collective:admin` |
| registry `isAdminInCollective` (visibility filter, profile edits, public-profile toggle) | admin step-in on member governance | `collective:admin` |
| registry `GET /v1/billing/policy` | the cost-distribution policy read | `billing:read` (unchanged) |
| meter `GET /v1/distribution` | the per-Partner cost split | `billing:read` (unchanged) |

The judgement call the audit asked for on the meter: `checkBillingRead` guards
cost data and nothing else — it keeps `billing:read` honestly. The web tier
needs no changes anywhere: it holds no RBAC and reflects the registry's
200/403 (ADR-0042's pattern, unchanged).

### 3. `billing:read` means billing again

After this ADR, holding `billing:read` opens the costs surfaces and nothing
else. The previously-impossible distinction now exists and is tested: a
partner granted only `billing:read` (via a custom role) can read the
collective's cost split but is denied the admin console, the audit trail, and
admin step-in on member profiles.

## Consequences

- `collective.admin` now carries: `billing:read`, `billing:configure`,
  `collective_admin:grant`, `channel:create`, `channel:manage`,
  `membership:approve`, `integration:manage`, `collective:admin`.
- Future admin-surface additions gate on `collective:admin` instead of
  borrowing whatever slug is nearby — the audit's drift vector closes.
- A custom "bookkeeper" role (billing-only reads) is now expressible without
  handing over the collective.
- E2E chapter 29 keeps its role-grant walk unchanged (the role carries the new
  slug) and gains the split's proof: billing-read-only partner → costs yes,
  console no.
