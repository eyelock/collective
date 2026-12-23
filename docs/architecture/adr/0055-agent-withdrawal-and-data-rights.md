# ADR-0055 — Agent withdrawal and interaction data rights (FR74)

**Status:** Accepted
**Implementation:** Implemented — verified in the 2026-06 compliance closeout (fresh-partner walk + e2e 38). The `agent_publications` delete now runs inside the withdrawal transaction as decided; the meter's analytics surface excludes withdrawn agents (the deferred "post-FR74 cleanup sweep" consequence); withdrawal notifications name the owner (ADR-0095 same-named copies)
**PRD:** FR74
**Supersedes:** —
**Related:** ADR-0012 (outbox), ADR-0015 (RBAC), ADR-0021 (collective_id in URLs)

## Context

EU AI Act (fully applicable August 2026) requires that Partners be able to withdraw agents and their
associated training/interaction data. Phase 4 Track C must ship FR74 before that deadline.

A Partner who withdraws an agent must be able to:
1. Remove the agent from active service (no new interactions accepted).
2. Have their historical interactions marked as withdrawn/historical, not hard-deleted (audit trail
   must survive; the Partner can request full deletion separately via FR76).
3. Have partners who previously interacted with the agent informed.

The existing `DELETE /v1/agents/{id}` performs a hard delete. This is incompatible with the
compliance requirement: the interaction audit trail must survive and partners must be notified.

## Decision

**Soft withdrawal, not hard delete.** We add `withdrawn_at TIMESTAMPTZ` to the `agents` table.
Withdrawing an agent sets this column rather than deleting the row.

**Interactions marked historical, not deleted.** We add `is_historical BOOLEAN NOT NULL DEFAULT
false` to `interactions`. Withdrawing an agent flips this flag for every interaction involving that
agent. Historical interactions are retained for audit but excluded from analytics aggregations in
future queries (FR76 handles full deletion on explicit request).

**Gateway lockout via registry.** The registry's `loadAgent` query (used by `handleAccessCheck`,
which the gateway calls on every `/v1/interact` call) adds `AND a.withdrawn_at IS NULL`. A withdrawn
agent returns 404 to the gateway → gateway rejects interactions with `agent not found`. No gateway
code change needed.

**Notifications written synchronously.** On withdrawal, the registry handler queries
`interactions` for distinct `caller_partner` values (excluding the owner), then writes one
`agent_withdrawn` notification per affected partner directly to `notifications`. This avoids
introducing a new notifier consumer for what is a one-shot, low-frequency operation. The existing
unique index on `(recipient_partner, notification_type, subject_id)` ensures idempotency on any
retry.

**Outbox audit event.** A single `agent_withdrawn` event is written to `outbox_events` for the
audit trail. The logger drains it to `interactions` via the standard pipeline; the notifier does
not project this event type (notifications are already written synchronously above).

**Owner's workspace view preserved.** `ListWorkspaceAgents` returns withdrawn agents to the owner
(with `withdrawn_at` populated) so the owner has a record of the withdrawal. The owner can see the
agent's detail page with a "WITHDRAWN" badge. No new ACLs are removed — the agent is simply no
longer accessible via the gateway.

**Marketplace unpublished atomically.** The withdrawal transaction also deletes the agent's
`agent_publications` row (equivalent to calling `Unpublish`). The marketplace listing returns 404
for the bundle immediately.

**Withdrawal is terminal.** Once withdrawn, an agent cannot be reactivated. This is consistent
with the compliance intent. The owner must create a new agent if they wish to resume. We do not
add a `reactivate` endpoint.

## Alternatives considered

**Hard delete:** Breaks the audit trail and loses interaction history the owner may need. Rejected.

**Notifier consumer for `agent_withdrawn`:** Adds a new projection loop and checkpoint for what is
a one-shot event. The synchronous write approach is simpler and just as correct for a low-frequency
operation. Rejected.

**Cascade-delete interactions:** Destroys audit history. Rejected. FR76 provides an explicit,
scoped deletion flow for Partners who want full erasure.

## Consequences

- `agents` table gains `withdrawn_at TIMESTAMPTZ` (NULL = active).
- `interactions` table gains `is_historical BOOLEAN NOT NULL DEFAULT false`.
- `POST /v1/agents/{id}/withdraw` is the withdrawal endpoint (owner only, `agent:delete` permission).
- The `DELETE /v1/agents/{id}` endpoint remains but is now reserved for admin/tooling use.
- Analytics queries (meter, web billing) should exclude `is_historical = true` rows where the
  intent is "active service usage" (deferred to FR76 / post-FR74 cleanup sweep).
- Web: the agent detail page gains a "Withdraw agent" danger-zone section visible only to the owner.
  Withdrawn agents show a `WITHDRAWN` badge; their ACL editor and engagement buttons are disabled.
