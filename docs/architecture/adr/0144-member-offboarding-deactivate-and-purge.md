# ADR-0144: Member offboarding — deactivate (soft) and purge (hard) paths

**Status:** Accepted
**Implementation:** Implemented — branch `feat/deactivate-member`; migrations `20260630181110_partner_deactivated_at` + `20260630220929_member_status_changes`.
**Date:** 2026-06-30
**Relates:** ADR-0120 (collective-direct invite — the on-ramp this inverts), ADR-0121 (Keycloak user creation at activation — Keycloak is also touched at deactivation), ADR-0077 (assignments dissolve — informs owned-resource handling), #235 (agent ownership transfer — deferred follow-on), compliance FR76 (GDPR erasure — the purge path addresses this)
**Closes:** #288
**Amended 2026-12-22:** corrected to what deactivation does: tokens already issued are refused, personal integrations and own-credential stores stop, waiting approvals are `stopped`, the member's agents keep answering, and reactivation does not restore what deactivation closed.
**Amended 2026-12-29:** external handles are proven before they count. An admin can release a deactivated member's handle, and purge clears a member's handle records; see [External handles](#external-handles-amended-2026-12-29).

## Context

Onboarding a member is first-class: ADR-0120/0121 define the invite → activate →
real Keycloak login path. **Offboarding has no product path.** There is no API
endpoint, CLI command, or admin-console affordance to remove or deactivate a member.
Without one, the only remedy is hand-run SQL plus a manual Keycloak user deletion
— the kind of "box surgery" the platform aims to avoid.

A motivating case is an account created without a login (ADR-0120's original gap), which needs a supported cleanup path.

A naive `DELETE FROM partners` is also insufficient — `partners` is FK-referenced
by ~35 tables with a mix of `ON DELETE CASCADE` and plain references. A correct
offboard must walk the FK graph deliberately. Additionally:

- **Keycloak identity** — for accounts created via ADR-0121, `partners.id == sub`.
  Offboarding must disable or delete the Keycloak user and revoke live sessions.
- **History** — a partner with interactions, forum posts, or authored content cannot
  be hard-deleted without orphaning records.
- **Owned resources** — a partner owns ≥1 workspace and its agents; offboarding must
  decide what happens to them.

## Decision

Two explicit modes with different semantics, both first-class:

### Mode 1: Deactivate (soft, reversible) — the safe default

A single `deactivated_at TIMESTAMPTZ` column on `partners`. Null = active.
Non-null = frozen. The timestamp is its own audit record.

**What deactivation does:**

1. **Stamps `partners.deactivated_at = now()`** — one column, no status enum.
2. **Disables the Keycloak user** (`PUT /admin/realms/{realm}/users/{id}` with
   `{"enabled": false}`) — blocks new logins and session refresh. It does not
   recall an access token already issued, so every service also looks the member
   up after verifying a token (Keycloak or collective-issued) and answers 401
   `account not active` if they are deactivated or gone (503 if the lookup
   fails). The lookup is not cached.
3. **Stops the member's long-lived tokens**, which are not Keycloak sessions: the
   personal access token (registry `/git/` routes) and the calendar feed token
   (gateway `/schedule/feed/`). Each token lookup matches only when the owner has
   no `deactivated_at`. The tokens are kept, so reactivation makes them work again.

**What deactivation does NOT do:**

- Does not delete any row (all history is preserved).
- Does not touch the partner's owned workspace, agents, or skills. They are frozen
  in place (see *Owned resources* below).
- Does not free the username for reuse (avoids identity collisions on reactivation).

**Reactivation** nulls `deactivated_at` and re-enables the Keycloak user. The
member regains access immediately, with the same tokens, integrations and routes.
It does not reopen what deactivation closed (stopped approvals, revoked
invitations, declined nominations) or replay what was refused or not sent in the
meantime.

### Mode 2: Purge (hard delete) — for never-activated orphans and GDPR erasure

Reserved for:
- **Never-activated orphans** — accounts with no history whatsoever.
- **GDPR erasure requests** — compliance FR76.

Purge is gated: the registry pre-checks for any `interactions`, `discussion_messages`,
or `role_assignments` (scoped to project) rows before allowing a hard delete. If any
exist, the API returns 409 with the blocking constraint. Keycloak: the user is
**deleted** (not disabled) on purge.

### Who can do which

- **Deactivate / Reactivate / Purge**: `collective:admin` only.
- Self-deactivation and self-purge are blocked (prevents lock-out).
- No two-party requirement in this slice (noted as open thread).

---

## Full freeze/hide scope (deactivation effects)

Deactivation is a collective-wide freeze. The table below records **every surface
where a partner's presence must change on deactivation**, what the correct behaviour
is, and whether it is implemented in this branch.

The key policy distinction:

| Category | Policy |
|---|---|
| **Discovery surfaces** | Partner and their owned content are hidden from all non-admin views |
| **Participation surfaces** | Historical content stays; partner is shown as deactivated where attribution matters; the partner can take no new action |
| **In-flight work items** | Closed on deactivation (they can never progress without login) |
| **Historical / billing records** | Never touched — these are the audit trail and the reason `purge` requires zero history |

### Discovery surfaces — hidden from non-admin views

| Entity | Column | Filter added | Status |
|---|---|---|---|
| `partners` | `deactivated_at` | `AND deactivated_at IS NULL` on `ListMembersFiltered` | ✅ Done |
| `agents` (Discover, owner list) | `owner_partner → partners.deactivated_at` | `AND (owner_partner IS NULL OR p.deactivated_at IS NULL)` | ✅ Done |
| `agents` (public showcase) | `owner_partner → partners.deactivated_at` | `AND p.deactivated_at IS NULL` on `ListPublicAgents` | ✅ Done |
| `agents` (count badge) | same | same filter on `countAgents` | ✅ Done |
| Partner public profile (`/people/<handle>`) | `deactivated_at` | Return 404 when `deactivated_at IS NOT NULL` — handle resolution goes through `ListMembersFiltered`, which already excludes deactivated partners for every caller | ✅ Done |
| Workspace members list | `role_assignments.partner_id → partners.deactivated_at` | `ListMembers` selects `deactivated_at` for every row; `handleListWorkspaceMembers` applies the shared `isDeactivated` predicate via `filterDeactivated`, stripping frozen rows unless the caller is `collective:admin` (who sees them badged) | ✅ Done |
| Project members list | same | Same shared-predicate pattern in `handleGetProject` / `ListPartnerMembers` | ✅ Done |
| Network edge list (associate's introducer view) | `network_membership.member_partner_id` | `ListNetwork` no longer filters — it's the introducer's own relationship roster, not a discovery surface. `deactivated_at` rides through and `network.html` renders the row as frozen ("no login", muted, badge) instead of hiding it | ✅ Done |
| Costs page caller picker | `usage_aggregates.caller_partner` | `peopleOptions` sources from `/v1/members`, which already excludes deactivated partners | ✅ Done |
| Agent owner filter in Discover | `agents.owner_partner → username` | Discover's per-card owner variants are built from the already-filtered `/v1/agents` rows — no separate distinct-owner query exists to leak a deactivated owner | ✅ Done |

### Participation surfaces — attribution preserved, status shown

These entities contain historical content authored by the partner. Content stays
visible (attribution would be lost or confusing if removed). Where the partner
appears as an active participant, a "deactivated" indicator is shown in admin
contexts. The partner can create nothing new. Content can still appear that
involves them: their agents keep answering, skill evaluations they enrolled keep
running, and a comment arriving through a collective-owned integration under their
proven handle is still attributed to them, until an admin releases it.

| Entity | Column | Policy |
|---|---|---|
| `discussions` (forum threads) | `started_by` | Thread stays; author shown as deactivated |
| `discussion_messages` | `author_partner` | Messages stay; author shown as deactivated |
| `projects` | `created_by_partner` | Project stays (membership is via role_assignment) |
| `project_tasks` | `assignee_partner`, `created_by_partner` | Task stays; assignee shown as deactivated / unassigned in UI |
| `project_deliverables` | `created_by_partner` | Deliverable stays; author shown as deactivated |
| `project_agents` | `owner_partner`, `added_by` | Agent stays in project but deactivated-owner agents are already hidden from Discover |
| `review_threads` | `asker_partner`, `target_partner` | Thread stays open but cannot progress (no login). Shown as stalled. |
| `consultancy_engagements` | `provider_partner`, `client_partner` | Engagement stays; UI shows it is stalled (deactivated party) |
| `messages` (network edge) | `author_partner_id` | Messages stay; author shown as deactivated |
| `nominations` | `associate_partner_id` | Pending nomination for the deactivated partner is auto-declined |

### In-flight work items — auto-cancelled on deactivation

These items require the partner to take future action. Once deactivated they can
never progress, so they are cancelled at deactivation time.

| Entity | Column | Action |
|---|---|---|
| `invitations` (pending, sent by deactivated partner) | `inviter_partner_id` | Mark `status = 'revoked'` — invitees can no longer accept |
| `pending_interactions` (awaiting this partner's approval) | `owner_partner` | Set status to `stopped`, with the admin as decider; notify caller. A request made afterwards is refused as "not taking requests" and nothing is queued, until reactivation |
| `nominations` (this partner nominated for full membership) | `associate_partner_id` | Auto-decline the nomination |

### Historical / billing records — never touched

| Entity | Notes |
|---|---|
| `interactions` | Billing and audit record; `PurgeMember` is blocked if any exist |
| `llm_usage` | Per-LLM-call attribution; billing record |
| `usage_aggregates` | Rolled-up billing; never mutated by offboard |
| `demand_signals` | Demand analytics; never mutated |
| `acl_changes` | Audit trail for ACL edits; never mutated |
| `consultancy_sla_breaches` | Historical SLA record; never mutated |

### Admin-only visibility (not filtered — admin sees everything)

Admin callers bypass the `deactivated_at` filter on all discovery surfaces.
The admin console shows deactivated members with a visual indicator and
Reactivate / Remove actions.

---

## Owned resources on deactivation

A partner owns ≥1 workspace and the agents in it. On deactivation:

- **Workspace** — remains in the DB; no members can be added or removed while the
  owner is deactivated (write operations require an authenticated session).
- **Agents** — hidden from all non-admin discovery surfaces (Discover, owner filter,
  public showcase). They keep answering under their existing ACLs. Agents are NOT
  deleted or withdrawn.
- **Personal access tokens and calendar feed tokens** — remain in DB; refused at
  lookup while the owner is deactivated (see *Mode 1* above).
- **Personal integrations** — remain in DB, and are not used while the owner is
  deactivated: inbound webhooks are refused, nothing is sent, the calendar is not
  polled and the partner's own model key is not used. A forum's or ticket's link
  through one pauses until the partner is reactivated or a collective-owned
  integration replaces it. Collective-owned integrations are unaffected.
- **Stores** — one that reads with the partner's own S3 or GitHub credentials is
  not read or written, so exporting a skill bundle that includes it fails.
- **Notification routes, handle links and proofs** — remain in DB; nothing is
  sent to the partner, and email from their proven address is refused.

Ownership transfer is deferred to #235. It is needed to give an agent an owner
who can approve requests and manage it.

### Where the deactivated check lives

The rule is read at the point of use, so nothing is switched off at deactivation
or restored at reactivation: the token lookup in each service (session, personal
access and calendar feed tokens), the permission and platform model admin
queries, the integration and store credential queries, the email sender lookup
and the notification fan-out and delivery.

Deactivation and purge are both refused (422 `last_platform_admin`) for the
only active platform model admin ([ADR-0150](0150-platform-model-admin.md)).

---

## External handles (amended 2026-12-29)

A handle is proven before it counts ([ADR-0135](0135-external-identity-resolution.md)), and one member at a time holds a proven handle. A deactivated member keeps their proofs, and cannot remove them, so nobody else can prove those handles.

**Admin release.** A collective admin releases such a handle, in the console under **Members** → **Handles held by deactivated members**, with `collective member release-handle <id>`, or with `POST /v1/admin/external-identities/{id}/release`.

- It reaches email proofs and proofs made through collective-owned integrations. A proof on the member's personal integration stays theirs.
- It is refused while the member is active: they remove the link themselves.
- The ended proof is the record of which handle was released, whose it was, who released it and when. The list shows the last 100 releases.
- The member keeps the link, not proven, so it is there if they are reactivated. They are not notified.
- A colleague then proves the handle themselves. Messages already credited to the member stay theirs.

**Purge** takes the member out of the handle records in its own transaction. Unproven links, email links (proven, ended or released) and codes are deleted. A proof made through an integration is kept with no member, ended if it was not already, so a later holder is never credited with the earlier messages. So the record of releasing an email handle lasts only until the member is purged.

---

## Purge pre-check scope

`PurgeMember` blocks with 409 if any of the following exist for the partner:

- `interactions` where `caller_partner = partnerID`
- `discussion_messages` where `author_partner = partnerID`
- `role_assignments` where `partner_id = partnerID AND scope_type = 'project'`

Other tables (reviews, consultancies, nominations) are FK-cascaded or resolved at
deactivation time and are therefore not blocking constraints for purge.

The pre-check uses `discussion_messages.author_partner` for per-message
attribution; `discussions` has no `author_partner_id` column (its column is
`started_by`).

---

## Surfaces

### Schema (migration)

```sql
ALTER TABLE partners ADD COLUMN deactivated_at TIMESTAMPTZ;
```

### Registry

- `DeactivateMember(ctx, collectiveID, partnerID)` — stamp `deactivated_at`.
- `ReactivateMember(ctx, collectiveID, partnerID)` — clear `deactivated_at`.
- `PurgeMember(ctx, collectiveID, partnerID)` — pre-check, ordered FK-safe delete.
- `ListMembersFiltered` gains `AND (p.deactivated_at IS NULL OR $adminFlag)`.
- `ListAgents` / `countAgents` gain `AND (owner_partner IS NULL OR p.deactivated_at IS NULL)`.
- `ListPublicAgents` gains `AND p.deactivated_at IS NULL`.
- Internal endpoints (called by gateway after KC step, call-token required):
  - `POST /v1/internal/members/{partner_id}/deactivate`
  - `POST /v1/internal/members/{partner_id}/reactivate`
  - `DELETE /v1/internal/members/{partner_id}`

### Gateway / Keycloak

`kcProvisioner` interface gains `disableUser` / `enableUser`. Internal registry
calls are authenticated with a collective-signed call-token, matching the
`visibilityClient` / `partyClient` pattern. Each action has its own audience:
`collective:internal/offboard/deactivate`, `collective:internal/offboard/reactivate`
and `collective:internal/offboard/purge`. The registry also requires the token's
`caller_partner_id` to equal the `{partner_id}` in the path.

### API endpoints (gateway, `collective:admin` gated, JWT required)

- `POST /v1/admin/members/{partner_id}/deactivate`
- `POST /v1/admin/members/{partner_id}/reactivate`
- `DELETE /v1/admin/members/{partner_id}` — purge (409 if history blocks)

### Admin console (`services/web`)

- Members table: Status column with Deactivate / Reactivate / Remove buttons.
- Deactivated rows: muted opacity, `deactivated` badge.
- Self-action blocked (renders `—` for the logged-in admin's row).

### CLI

- `collective member deactivate <username>`
- `collective member reactivate <username>`
- `collective member remove <username>`

---

## Remaining implementation — CLOSED (H2, #424)

All six freeze/hide items are now implemented, driven by one shared predicate
(`isDeactivated(deactivatedAt *time.Time) bool` + `filterDeactivated[T]`, both
in `services/registry/offboard_predicate.go`) instead of six ad-hoc checks:

1. **Partner public profile 404** — was already correct: `GET /people/<handle>`
   resolves the handle via `ListMembersFiltered` (`/v1/members`), which
   excludes deactivated partners unconditionally, so an unknown/deactivated
   handle renders the existing honest 404.
2. **Workspace / project member lists** — `ListMembers` / `ListPartnerMembers`
   now select `deactivated_at` for every row instead of filtering in SQL;
   `handleListWorkspaceMembers` / `handleGetProject` apply the shared
   predicate, stripping frozen rows for everyone except `collective:admin`
   (who sees them muted with a `deactivated` badge — same visual pattern as
   the admin members list).
3. **Network edge list** — reclassified: this is the introducer's own durable
   relationship roster, not a public discovery surface, so `ListNetwork` no
   longer filters at all. `deactivated_at` rides through and the Associates
   table on `/network` renders the row as frozen ("Frozen — no login", muted,
   badge) rather than making the edge vanish.
4. **Costs page caller picker** — was already correct: `peopleOptions` sources
   from `/v1/members`, which already excludes deactivated partners.
5. **Discover owner filter dropdown** — was already correct: Discover's
   per-card owner variants are built from the already-filtered `/v1/agents`
   rows; no separate distinct-owner query exists to leak a deactivated owner.
6. **Auto-cancel in-flight items** — was already implemented in
   `DeactivateMember` (one transaction): pending invitations the partner sent
   are marked `revoked`, `pending_interactions` awaiting their approval are
   `stopped`, and pending nominations for their full membership are
   auto-declined.

Net new code was items 2 and 3 (workspace/project member lists needed an
admin-bypass-with-badge; the network edge list needed to stop filtering and
start annotating). Items 1, 4, 5 and 6 needed no change. e2e chapter 67 now
asserts all six (T67.12–T67.17).

---

## Consequences

- **No box surgery.** Orphaned-account cleanup and member departures have a supported, transactional, audited path.
- **History is preserved.** Deactivated members' content remains attributable.
- **Access stops immediately**, at the cost of one partner lookup per request in
  each service.
- **Reactivation is clean** — no data reconstruction needed.
- **Owned agents are frozen, not deleted** — conservative; defers ownership to #235.
- **Purge is safe-by-design** — history pre-check blocks accidental erasure.

## Open threads

1. **Two-party confirmation for full Partner purge** — whether a second admin
   should confirm.
2. **Username reuse after purge** — whether to keep a tombstone for a purged
   username.
3. **Owned workspace/agents on purge** — a "transfer ownership and purge"
   compound operation.
4. **Erasure of interaction payloads** — a compliance track deliverable (FR76),
   with purge as the entry point.
5. **Forum threads started by a deactivated partner** — whether to mark them
   "author deactivated" or transfer moderation to a collective admin.

## References

- Issue: #288
- On-ramp inverse: ADR-0120, ADR-0121
- Owned-resource context: ADR-0077, #235
- Keycloak provisioner: `services/gateway/keycloak.go`
- Compliance context: FR76 (GDPR erasure)
