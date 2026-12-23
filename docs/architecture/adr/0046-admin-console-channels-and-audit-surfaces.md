# ADR-0046: Admin console — channels oversight + an audit surface scoped to ACL changes

**Status:** Accepted
**Implementation:** Done — registry `GET /v1/admin/channels` + `GET /v1/admin/audit` (both behind the collective.admin gate, via the `channelStore`/`aclStore` seams); web renders them as two more `/admin` sections; E2E `29-admin-console.sh` covers the gate.
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

The collective admin console (ADR-0042) shipped read-mostly with members, agent
oversight, a billing link, and an activity rollup; ADR-0043 added grant/revoke.
The capability-#10 row also names **channels** and **audit** — the last two
read-only surfaces needed to call the console's first pass complete.

Two questions:

1. **Channels** — there's a per-Partner channels API (`/v1/partners/{username}/channels`)
   but no collective-wide view, and an admin wants delivery *health*, not just a
   list.
2. **Audit** — what is the honest "audit" surface? The platform has exactly one
   real audit trail: `acl_changes` (before/after snapshots, `changed_by`,
   `reason`, `changed_at` — ADR-0019). Role grants carry `granted_at`/`granted_by`
   on the *current* assignment, but **revokes delete the row**, so there is no
   role-change history to show. Interaction history is usage, not audit.

## Decision

**Add two collective.admin-gated read endpoints, consumed as two more `/admin`
sections.** Both reuse the console's existing gate (`billing:read` at collective
scope, the collective.admin marker — ADR-0042) via a shared `adminGate` helper,
and route through the existing repository seams (ADR-0030) so their SQL stays
E2E-owned.

1. **`GET /v1/admin/channels`** (`channelStore.ListCollectiveChannels`) — every
   channel in the collective with the owning Partner's username and a
   **delivery-health rollup** (`ok` / `permanent_failure` / `pending+retry`
   counts) aggregated from `channel_deliveries`. Read-only oversight; Partners
   still manage their own channels.

2. **`GET /v1/admin/audit`** (`aclStore.ListCollectiveACLChanges`, capped at 100)
   — the collective-wide **ACL** audit trail: a flat projection of `acl_changes`
   (agent, who changed it, reason, when), the collective-scoped peer of the
   per-agent ACL history page. **The audit surface is deliberately scoped to ACL
   changes** — the one complete trail that exists — rather than faking a
   general-purpose activity feed.

## Consequences

- **Honest, not aspirational.** The audit view shows what is actually recorded.
  **Role grant/revoke is outside its scope** — auditing it takes a dedicated
  audit table that keeps revoked grants. The web section states the scope in
  plain text rather than implying completeness.
- **`/admin` now makes five upstream reads** (members, agents, channels, audit,
  distribution). Each degrades independently: members is the gate (hard-fails to
  a 403/console-hidden), the other four hide their section on error and leave the
  rest of the console intact. Acceptable for a low-traffic admin page.
- **`billing:read` keeps accreting collective-admin reads.** Same trade-off
  ADR-0042 recorded; a dedicated `collective:read` permission can supersede it
  later and narrow `billing:read` back to billing.
- **No new permission, no schema change** — pure reads over existing tables.

## Alternatives considered

- **A general "activity/audit" feed** stitching interactions + role changes +
  ACL changes. Rejected: interactions are usage (already the activity rollup),
  and role changes have no history — it would be a partial feed dressed as a
  complete one. Scope audit to the real trail and name it honestly.
- **Separate `/admin/channels` and `/admin/audit` pages** instead of inline
  sections. Rejected for now: the console's value is one consolidated home, and
  five reads on an admin page is fine. If sections grow heavy, splitting to
  sub-pages (or lazy htmx loads) is a clean later move.
- **Redact channel addresses.** Considered; kept them visible — a collective
  admin overseeing delivery health legitimately needs to see the target, and
  these are the Partners' own configured channels within one tenant.

## References

- ADR-0042 (admin console scope + gate), ADR-0043 (role-assignment gating),
  ADR-0019 (ACL audit snapshots), ADR-0030 (repository seam), ADR-0021 (collective from token)
- `services/registry/admin_http.go`, `channel_store.go`, `acl_store.go`;
  `services/web/handlers_admin.go` + `templates/admin.html`; `tests/e2e/29-admin-console.sh`
