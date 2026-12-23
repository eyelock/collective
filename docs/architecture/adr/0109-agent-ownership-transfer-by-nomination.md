# 0109 — Agent ownership transfer: a partner agent becomes collective-owned by nomination

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-16
- Closes: #235
- Builds on: ADR-0094 (agent ownership scopes), ADR-0095 (template seeding), ADR-0106 (platform agents born per-collective), ADR-0044/ADR-0043 (full membership is a collective decision)
- Mirrors: FR63 partner-membership nominations (`nominations` table, `services/registry/nominations*.go`)

## Context

ADR-0094 gave agents two ownership scopes — partner-owned (today's default) and
**collective-owned** — and ADR-0106 made every new collective inherit c0's
collective-owned set, so *"marking any agent `owner_scope='collective'` in c0
propagates it to every future collective for free."* ADR-0106 named the missing
input mechanism explicitly and parked it: *"the partner→collective
**ownership-transfer** path (convert any partner agent into a collective agent,
template or not) is filed separately as its own issue + ADR."* This is that ADR.

The only way to make an agent collective-owned today is a hand-written migration
(the `20260607080518` fixture flip). There is no in-product path for a partner to
offer their working agent up as platform machinery, and no governance around the
decision. The direction (#235) is a nomination process, much like associate → partner, approved by a Collective Admin
and initiated by the Partner who owns the agent.

Full Partner membership is already a two-party collective decision (ADR-0044): a
Partner **nominates**, a `collective.admin` **approves** (`services/registry/
nominations*.go`). Promoting an agent into the collective's own set is the same
shape of decision about a different subject — so it takes the same shape of
mechanism.

## Decision

### 1. Promotion is a nomination, approved by a collective admin

A new `agent_nominations` table mirrors `nominations` exactly (status
`pending`→`approved`/`declined`, one resolution, audit columns), keyed
tenant-first. A partial unique index `(collective_id, agent_id) WHERE
status='pending'` allows at most one open nomination per agent.

- **Only the owner nominates** (consent: it's their original agent). `POST
  /v1/agents/{id}/nominate` is gated by `agent:edit` at the agent's own
  workspace — the same authority that lets the owner change the agent is what
  lets them offer it up. The body carries the **proposed `is_template`** and an
  optional rationale. A nomination is refused (409) for anything not an active,
  partner-owned agent **whose name is still free at the collective**
  (`canNominateAgent`). The name check matters because a per-partner template
  copy (ADR-0095) is partner-owned yet shares its name with the collective
  template it came from — it is already represented, so it is rejected at
  nomination time rather than dead-ending at approve.
- **Only a collective admin resolves it.** `GET /v1/agent/nominations`,
  `POST /v1/agent/nominations/{id}/approve`, and `…/decline` are gated by
  `agent:manage_collective` at collective scope — the ADR-0094 permission that
  already governs collective-owned agents. (Singular `agent/` is a deliberately
  separate path tree from `/v1/agents/{id}` — no route ambiguity, and it reads
  as the sibling of the partner `/v1/nominations` queue.)

### 2. Approval flips the row in lock-step, in one transaction

Approval re-scopes the **same agent row** (the id never changes, so every
inbound reference — ACLs, history, bundles — follows for free):

- `owner_scope='collective'`, `owner_partner=NULL`, `workspace_id=NULL` — the
  exact lock-step the ADR-0094 `agents_owner_scope_ownership` CHECK demands.
- `is_template` is set from the nomination (admin may override at approve time).
  `false` = constitutional singleton; `true` = also copied per-partner at birth
  (ADR-0095/0106 machinery, unchanged — it reads `is_template`, so the promoted
  agent simply joins the copied set or the shared set with no new code).
- `plugin_id=NULL`. A collective agent is not tied to one partner's plugin —
  the same drop ADR-0106 makes when seeding c0's set into a new collective.
- **ACLs are retained as-is.** They are keyed by the unchanged `agent_id`, so
  they carry over without a copy; the admin can edit them afterward through the
  existing `/v1/agents/{id}/acls` surface (now gated `agent:manage_collective`
  via `requireAgentManage`). Retain-not-rewrite is the least-surprise default —
  promotion changes *who owns* the agent, not *who may reach* it.
- A **name-collision guard** also runs inside the approve transaction: if a
  collective agent of the same name exists, approval is refused (409) rather than
  tripping the `uniq_agents_collective_scope_name` partial index with a raw
  constraint error. This is the authoritative guard — it closes the
  nominate→approve race (two same-named agents nominated, first approve wins) that
  the nominate-time check alone cannot.

The transaction marks the nomination `approved` and emits `agent.promoted` on the
outbox. A decline is the partner-membership decline verbatim.

### 3. Billing and history need no migration

ADR-0094 §6 already decided a collective agent's cost **follows the caller**, and
the denormalised `owner_partner` on `interactions`/`usage_aggregates` records who
was billed *at the time*. Historical rows therefore keep the old owner (true to
what happened); interactions after promotion bill the caller (true going
forward). Nothing rewrites history.

### 4. The reverse direction is *withdraw*, not auto-demote

The reverse of promotion is **retirement via the existing withdraw**
(`withdrawn_at`), which already works for collective agents through
`requireAgentManage`. We deliberately do **not** auto-demote a collective agent
back to a partner: once `workspace_id`/`owner_partner` are NULL the original home
may be gone, and "which partner gets it back" has no safe default. An explicit
collective→partner **re-assignment** (admin picks a target owner) is a coherent
future admin action — ADR-0094 already noted the column carries it ("a re-scope,
not a new table") — but it is out of scope here, and not needed for the c0
reference-seeding use case this unlocks.

### 5. Surfaces

- **API + CLI** are the input mechanism (#235): owner nominates via `collective
  workspace agent nominate <name> [-template] [-rationale …]`; admin reviews via
  `collective agent-nomination list | approve <id> | decline <id>`.
- **Web** folds both nomination kinds into the one `/nominations` page as
  sibling sections — **Partner nominations** and **Agent nominations** — and adds
  a *"Nominate for collective ownership"* affordance on the owner's agent-detail
  page (display-hint gated, ADR-0091). No separate page; the admin reviews
  partners and agents in one place.

## Consequences

- The c0-as-reference loop (ADR-0106) gains its product-level input: an admin can
  grow a fresh collective's standard agent set by promoting an agent in c0 — no
  migration, no code change — and every future collective is born with it.
- Consent is structural: an agent only leaves a partner's ownership because that
  partner offered it and an admin agreed — never a unilateral admin grab.
- The flip reuses the existing CHECK, partial unique index, copy-on-create
  machinery, and `requireAgentManage` gate — the promoted agent is
  indistinguishable from a migration-seeded one the moment it lands, including
  vanishing from the owner's personal surfaces (ADR-0094 §3, for free once the
  workspace link is NULL).
- The name-collision guard is the one sharp edge: an agent whose name already
  lives at the collective can't be promoted to the same scope. The common case —
  a per-partner template copy whose name is already a collective template — is
  caught up front at nomination (the owner never sees a Promote affordance for
  it); the rarer nominate→approve race is caught authoritatively inside the
  approve transaction. Either way the partner is told why, never a raw constraint.
