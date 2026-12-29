# ADR-0054: Interaction approval gate — owner pre-invocation approve/stop (FR31)

**Status:** Accepted. Superseded **in part** by [ADR-0197](./0197-an-approval-is-claimed-before-its-run.md) — an approval is claimed before its run (section 5 and Atomicity); the rest stands.
**Implementation:** Implemented
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** ADR-0197 **in part** — section 5 and the Atomicity point: an approval is marked `approved` before the run, and its event is written after it.

## Context

**FR31:** *"An agent owner can intervene in an incoming interaction — approve it
before the agent acts on it, or stop it."* This is the last `❌` requirement in
the v0.2.0 matrix; every other engagement-spectrum control already exists.

Today an authorised `assistant`-level call runs to completion inside the
`POST /v1/interact` request: `handleInteract` resolves access, then the `default`
arm either dispatches to a Partner runtime (ADR-0038) or calls `invokeAgent`
in-process, and returns the agent's reply synchronously. The owner has no chance
to see the request before their agent answers it. The other spectrum levels
already have human gates of their own — `question` waits for the owner to
`POST /v1/answer`; `review`/`consultancy` are human-to-human threads the owner
opts into — so **FR31 is specifically about the one path that invokes the agent
automatically: `assistant` (local canned/LLM) and its Partner-runtime variant.**

The relevant existing shape:

- `interactions` is a **read-model projected by the logger** from outbox events
  (ADR-0012). The gateway never INSERTs or UPDATEs it; it emits
  `interaction.executed` and the logger lands the row. `interactions.status` is
  free-form `TEXT` (no CHECK on `develop`), and `engagement_level` carries a CHECK
  that already includes `assistant`.
- Stateful, transitionable engagements (`review`, `consultancy`) keep a
  **dedicated gateway-owned table** (`review_threads`, `consultancy_engagements`)
  for their lifecycle, and still emit outbox events so the meter/notifier/audit
  projections work. Authority is **ownership + participation**, never an RBAC slug
  (ADR-0044 §"out of scope").
- The notifier's `deriveNotifications` is a pure function switching on
  `engagementLevel` then `status`; recipients are read from columns already on the
  interaction row (`owner_partner`, `caller_partner`) or carried in-band on the
  response payload — no extra DB lookup.

This ADR adds the gate by **deferring the invocation**, reusing all three of those
patterns.

**Out of scope (do not touch):** RBAC / permission slugs / membership tiers — the
gate is pure agent ownership, like review/consultancy. The `consultancy`
accept/decline/resolve lifecycle is its own thing; `stop` here is **not** a
consultancy verb (see "What's deferred").

## Decision

Add a **pre-invocation approval gate**. When an agent is marked
`requires_approval`, a qualifying interaction is **not run**; it is parked as a
`pending_interactions` row, the caller gets `202 Accepted` with a pending
interaction id, and the owner is notified. The owner then **approves** (the
gateway runs the agent synchronously and records the real interaction) or
**stops** it (terminal; the caller is notified). Because the agent never starts
until approval, there is nothing to pause or resume mid-flight.

### 1. Why a pre-invocation gate, not a mid-execution pause

The gateway invokes agents **synchronously inside the HTTP request** (10s
`WriteTimeout`; local `invokeAgent` or a runtime round-trip). A "pause the agent
mid-execution" model would mean holding an open connection and an in-flight
goroutine open across an **unbounded human-decision window** — minutes to days.
That is the wrong blast radius: tied-up gateway resources, timeouts, no clean
resume point if the process restarts, and an agent half-run with side effects.

A **pre-invocation gate sidesteps all of it**: the agent is never started, so
there is no execution to suspend. The deferred request is durable state in
Postgres; approval re-enters the *same* invocation path fresh. The caller's
`POST /v1/interact` returns immediately (`202`) instead of blocking. This matches
how `question` already defers "the human must act" work — record now, act later —
rather than holding a socket.

### 2. Scope — which interactions are gated

The gate applies **only to engagement levels that auto-invoke the agent**:
`assistant` (local canned/LLM, including the `onboarding-guide` special-case) and
its **Partner-runtime** variant (ADR-0038). Concretely, the check sits at the top
of `handleInteract`'s `switch` **`default:` arm**, *after* `resolveAccess`
succeeds and *before* both the runtime-dispatch branch and `invokeAgent`.

`probe`, `question`, `review`, `consultancy` are **not** gated:

- `probe` is a cheap meta capability signal, not the agent doing work.
- `question` / `review` / `consultancy` are human-mediated and already have their
  own gates (answer / participation / accept-decline). Gating them would be a
  redundant second gate on a path the agent doesn't auto-run.

### 3. Data model — `agents.requires_approval` + a dedicated `pending_interactions` table

`interactions` is a projection (logger-owned, append-only). The gate's *state*
(does this deferred request still await a decision?) cannot live there without
giving the gateway a second write path and UPDATE semantics on an event log.
So, exactly as `review`/`consultancy` did, the lifecycle gets a **dedicated
gateway-owned table**; the gate's *events* still flow through the outbox into
`interactions` for audit/meter/notifier.

```sql
-- the owner toggle
ALTER TABLE agents ADD COLUMN requires_approval BOOLEAN NOT NULL DEFAULT FALSE;

-- the deferred-invocation state
CREATE TABLE pending_interactions (
  id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id    UUID NOT NULL REFERENCES collectives(id),
  agent_id         UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  agent_name       TEXT NOT NULL,
  caller_partner   UUID NOT NULL REFERENCES partners(id),  -- who made the request
  owner_partner    UUID NOT NULL REFERENCES partners(id),  -- who approves/stops
  engagement_level TEXT NOT NULL,                          -- 'assistant' (the gated level)
  request_payload  JSONB NOT NULL,                         -- replayed verbatim on approve
  agent_snapshot   JSONB NOT NULL,                         -- agent invoke config as-of-request (§4)
  status           TEXT NOT NULL DEFAULT 'pending_approval'
                   CHECK (status IN ('pending_approval','approved','stopped')),
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  decided_at       TIMESTAMPTZ,
  decided_by       UUID REFERENCES partners(id),
  result_outbox_id UUID                                    -- the interaction.executed emitted on approve
);
CREATE INDEX idx_pending_interactions_owner
  ON pending_interactions (owner_partner, created_at DESC) WHERE status = 'pending_approval';
CREATE INDEX idx_pending_interactions_collective ON pending_interactions (collective_id);
```

Notes:

- **`id` is the public interaction id.** The `202` body returns it as
  `interaction_id`, the CLI passes it back to approve/stop, and the gate's outbox
  events use it as their `outbox_id` — so the parked row, the projected
  `pending_approval` interaction, and the later `approved`/`stopped` event all
  share one id. One thing to track, end to end.
- **`interactions.status`** needs no migration — it is free-form `TEXT NOT NULL`
  with no CHECK (confirmed in `00001_baseline.sql` after the goose cut-over,
  ADR-0053); the new event statuses `'pending_approval'` and `'stopped'` just
  project. `engagement_level` stays `'assistant'` throughout (no CHECK change).
- **Migration** lands as a new goose migration via `make migrate-create
  NAME=interaction_approval_gate` (ADR-0053) — `tools/migrate/migrations/00002_*.sql`,
  with a matching `+goose Down`. The `00001_baseline.sql` is **never edited**.

### 4. Why snapshot the agent config (not re-resolve at approve time)

On **approve**, the actor is the **owner**, and the gateway holds only the owner's
JWT. It therefore *cannot* re-run `ResolveAccess` as the original caller (no token
to forward, and the ACL decision is the caller's, not the owner's). So the gate
captures the fields `invokeAgent` needs — `name`, `system_prompt`,
`response_field`, `runtime_url`, `owner_partner`, `owner_username`,
`classification` — into `agent_snapshot` at gate time, and replays them on
approve. This also gives clean **"approve *this* request against the agent as it
was proposed"** semantics and avoids a second registry round-trip.

### 5. Gateway flow

```
POST /v1/interact (assistant, agent.requires_approval = true)
   resolveAccess ✓  ──▶  insert pending_interactions (pending_approval)
                          + emit interaction.executed {status: pending_approval}
                          ──▶  202 {status: pending_approval, interaction_id}
                                          notifier ──▶ owner "interaction pending your approval"

POST /v1/interactions/{id}/approve   (owner only; must be pending_approval)
   replay agent_snapshot + request_payload through invokeAgent / runtime dispatch
   apply Safeguards (assistant + ok)
   emit interaction.executed {status: ok|error}   ← the REAL interaction (meter counts it)
   UPDATE pending_interactions SET status=approved, decided_*, result_outbox_id
   ──▶ 200 {status: ok|error, result}             notifier ──▶ caller "approved"

POST /v1/interactions/{id}/stop      (owner only; must be pending_approval)
   emit interaction.executed {status: stopped}
   UPDATE pending_interactions SET status=stopped, decided_*
   ──▶ 200 {status: stopped}                       notifier ──▶ caller "stopped"

GET /v1/interactions?status=pending_approval       (owner-scoped list)
```

- **Endpoints** mirror the `/v1/consultancy/{id}/{accept,decline,resolve}`
  convention: `POST /v1/interactions/{id}/approve`, `POST /v1/interactions/{id}/stop`,
  `GET /v1/interactions?status=pending_approval`. Store seam per ADR-0030
  (`pending_store.go` interface + `pgx` impl; decision logic in `approval.go`).
- **Authorisation = ownership.** Both transitions require
  `pending.owner_partner == callerID`; non-owners get a silent `404` (don't leak
  existence), exactly like consultancy's participant check. **No new permission
  slug** (ADR-0015) — authority is ownership, as for review/consultancy.
- **Atomicity.** Approve/stop flip the row status and emit the lifecycle outbox
  event in one transaction (the consultancy `SetStatus` pattern). A conditional
  `WHERE status='pending_approval'` makes the transition idempotent — a double
  approve/stop returns `409`.

### 6. Notifier routing — status-first, because the gate is level-agnostic

The gate's events carry `engagement_level='assistant'`, which the notifier does
not currently route (assistant interactions are synchronous and notify no one).
Rather than bolt the gate onto an `assistant` case, `deriveNotifications` gets a
**status-first pre-check** (the gate could apply to any auto-invoking level):

| status | recipient | type |
|---|---|---|
| `pending_approval` | `ownerPartner` | `interaction_pending_approval` |
| `stopped` | `callerPartner` | `interaction_stopped` |
| `approved` | `callerPartner` | `interaction_approved` |

`subject_id` = the `pending_interactions.id`. Both recipients are columns already
on the interaction row, so `rc` stays `nil` — no DB lookup. The `approved → caller`
note closes the loop so the caller learns their parked request ran (the result
itself lands in the `interactions` projection).

### 7. Registry + CLI

- **Registry.** `requires_approval` becomes a first-class agent field: accepted on
  create/update, returned by `loadAgent` and on the `/v1/agents/{id}/access`
  response so the gateway sees it on the resolve hop. `registryAgent` in the
  gateway gains `RequiresApproval bool`.
- **CLI.** `collective workspace agent create … [-requires-approval]` and
  `… agent update … [-requires-approval | -no-requires-approval]`;
  `collective interactions pending` (list), `collective interaction approve <id>`,
  `collective interaction stop <id>`.

## Alternatives considered

- **Mid-execution pause/resume.** Rejected — holds a socket + goroutine open across
  an unbounded human window; no durable resume point; risks half-run side effects.
  The pre-invocation gate has nothing to pause (§1).
- **Write/UPDATE `interactions` directly from the gateway.** Rejected — breaks the
  logger-owns-`interactions` invariant (ADR-0012) and puts UPDATE semantics on an
  append-only event projection. The dedicated state table + projected events is the
  established `review`/`consultancy` pattern.
- **Re-resolve the agent at approve time instead of snapshotting.** Rejected — the
  owner's JWT can't stand in for the original caller's ACL decision, and
  config-drift-between-request-and-approval is a surprising semantic. Snapshot is
  deterministic and one fewer round-trip (§4).
- **Per-ACL-level approval** (e.g. gate only `bounded` callers, or per-subject).
  Deferred — `requires_approval` is a single agent-wide toggle for now; finer grain
  can layer on later without schema churn (it's an agent column, ACLs are separate).
- **Async queue / worker model** (park to a queue, worker drains approved items).
  Over-engineered for current volume; the synchronous re-invoke on approve is
  simpler and the approving owner gets the result inline.
- **A new RBAC permission slug for "can approve".** Rejected — authority is agent
  ownership, consistent with review/consultancy; no slug needed (ADR-0015).

## Consequences

**Positive:**
- Closes the last v0.2.0 `❌` (FR31) with the proven dedicated-table + outbox-event
  pattern; no new architectural shape.
- Caller is never blocked (synchronous `202`); the agent never half-runs.
- Audit/meter/notifier all work unchanged — the gate rides existing projections.
- No new RBAC; stays in the ownership-authority lane.

**Negative / costs:**
- A fourth gateway-owned lifecycle table (`pending_interactions`) alongside
  `review_threads` / `consultancy_engagements` / `questions`.
- `agent_snapshot` duplicates agent config at request time; intentional (§4), but
  it means an approved interaction reflects the agent as-of-request, not as-of-now.
- Two-step UX for gated agents — callers must understand "your request is awaiting
  the owner's approval" (surfaced via the `202` status + notification).

## What's deferred

Mid-execution pause; per-ACL-level / per-subject approval granularity; auto-expiry
of long-unanswered pending interactions (a notifier-tick sibling, as
`expireStaleProposals` is for consultancy); a caller-facing "fetch my interaction
result" endpoint (the result is in the `interactions` projection today);
stopping/cancelling an *in-flight* `consultancy` engagement (consultancy has its
own decline/resolve lifecycle — out of scope here).

## References

- PRD **FR31** (owner intervene — approve/stop before the agent acts)
- **ADR-0012** (Postgres outbox substrate — `interactions` is logger-projected)
- **ADR-0044** (`consultancy` — dedicated lifecycle table + outbox events; ownership
  authority; the closest precedent), **ADR-0020** (`review` — same substrate)
- **ADR-0030** (domain logic + store seam), **ADR-0038** (Partner-runtime dispatch —
  the gated `default` arm), **ADR-0015** (RBAC = permission slugs, not role names —
  why the gate uses ownership instead), **ADR-0053** (goose migrations — how the
  schema change lands)
- **ADR-0022** (`subject_id` on notifications)
- `services/gateway/main.go` (`handleInteract` `default` arm), `consultancy.go`
  (`transitionConsultancy` / `SetStatus` pattern), `services/notifier/main.go`
  (`deriveNotifications`)
