# 0094 — Agent ownership scopes: collective-owned agents

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-07
- Builds on: ADR-0014 (tenant isolation), ADR-0015 (permission slugs), ADR-0088 (`collective:admin`), ADR-0091 (registry-checked permission, web shows display hints)
- Relates: ADR-0077 (tiers), ADR-0095 (template seeding, depends on this), ADR-0096 (directory)

## Context

Every agent today is partner-owned: `agents.owner_partner` is `NOT NULL`, the
row lives in a workspace, and the unique key is `(collective_id, owner_partner,
name)`. The five platform-fixture agents (concierge, agent-builder,
onboarding-guide, tell-me-a-joke, tell-me-a-secret) are seeded as **Kai's** —
`owner_partner = …0001`, workspace `…1a…0001` (00001_baseline.sql,
20260526143329, 20260527143637). That was seed convenience, and it leaks.

Dogfooding (2026-06-07): the `/me` "Your agents" panel reads
`/v1/workspaces/<me>/agents` (handlers_me.go), so the moment a real person
logs in as Kai, the Concierge and Agent Builder sit in their personal list as
though they authored them. Collective-level agents should not appear in a Partner's own list; they belong in the Collective Admin settings under Agents. These are
platform machinery, not anyone's published work — they belong to the collective.

The product decision: introduce a **collective-owned agent scope**, distinct
from partner-owned. The platform fixtures move there. They vanish from every
partner's personal surfaces and are managed in the admin console.

## Decision

### 1. A collective owner-scope on agents

An agent is owned **either** by a partner (today's model, unchanged) **or** by
the collective. The collective-owned agent has no `owner_partner` and no
workspace home — it belongs to the tenant, not a workspace within it.

Schema shape (the migration is part of the implementing PR, not this ADR):

- Add `owner_scope TEXT NOT NULL DEFAULT 'partner' CHECK (owner_scope IN
  ('partner','collective'))`, mirroring `integrations.owner_scope` (ADR-0086) —
  the proven two-value column the codebase already reasons about.
- Relax `owner_partner` and `workspace_id` to `NULL`-able, with a CHECK that
  ties them to the scope: `partner` ⇒ both NOT NULL; `collective` ⇒ both NULL.
- The unique key gains the scope: partner agents stay
  `(collective_id, owner_partner, name)`; collective agents are
  `(collective_id, name)` where `owner_scope='collective'` (a partial unique
  index). `collective_id` stays NOT NULL on every row — tenant isolation
  (ADR-0014) is never relaxed; a collective agent is collective-**owned**, not
  collective-**less**.

### 2. Migration of the existing fixtures

concierge, agent-builder, and **onboarding-guide** become collective-owned
(`owner_scope='collective'`, `owner_partner` and `workspace_id` set NULL). Their
fixed UUIDs and ACLs (`open=full`) are untouched — only ownership moves.

> **Proposal (open question):** onboarding-guide joins concierge and
> agent-builder. It is the same platform-fixture family — a built-in that walks
> every new partner, owned by no one in particular and seeded by Kai for the
> same convenience reason. tell-me-a-joke and tell-me-a-secret do **not** move
> here: they are demo/template agents, and ADR-0095 makes them
> seeded-per-partner templates rather than collective fixtures. If onboarding-
> guide should instead be a seeded template (every partner gets their own
> editable copy), that is ADR-0095's mechanism, not this one — decide at
> implementation. The three-fixture split is the proposed default.

### 3. They leave every partner's personal surfaces

Collective agents disappear from:

- `/me` "Your agents" — `/v1/workspaces/<me>/agents` is workspace-scoped, so a
  no-workspace agent already falls out **for free**; no filter needed.
- `/me` "Your presence" — filtered by `owner_username == me`
  (handlers_me.go); a collective agent has no owner username, so it drops.
- The dashboard "Open a context →" footer — covered by ADR-0096's
  resolvable-entities rule (a collective agent is not a person to open).

### 4. They are managed in the admin console

The admin "Agents" tab (admin.html, fed by `/v1/agents`) splits into two
sub-tabs:

- **Collective agents** — the new collective-owned set. Create / edit / withdraw
  here, by a collective admin.
- **User agents** — today's flat list of partner-owned agents + owner,
  preserving the current oversight view exactly.

### 5. Management permission follows the ADR-0091 pattern

A new registry-checked slug — proposed `agent:manage_collective` — granted to
the `collective.admin` system role (the exact migration shape of ADR-0088 /
`integration:manage`). The registry enforces it on create/edit/withdraw of a
collective-owned agent; web renders the management affordances behind an
`IsCollectiveAdmin` **display hint** only (ADR-0091's contract: the registry
decides, the web hints). Partner-owned agents keep their existing workspace-
scoped `agent:create`/`agent:edit`/`agent:delete` gates (ADR-0015) — unchanged.

### 6. Invocation / billing attribution

`owner_partner` is load-bearing far beyond display: it is the approval step-in
authority (`pending.owner_partner == caller`, approval.go), the recognition
anchor, and the denormalised key on `usage_aggregates` and `interactions`
(both `owner_partner NOT NULL`). A collective agent has no partner owner, so:

**Decided: cost follows the caller.** A collective agent's
interactions are billed to **the partner who invokes it** — there is no
collective-self billing entity. The question looked complex and turned out
moot: the example agents (tell-me-a-joke, tell-me-a-secret) become per-partner
copies under ADR-0095, so their cost lands on the owning partner by
construction; the agents that stay collective-scoped and uncopied (concierge,
agent-builder, onboarding-guide) are used *by* a partner each time, and that
caller bears the cost. The denormalised `owner_partner` on
`usage_aggregates`/`interactions` rows therefore carries the **calling**
partner for collective-agent interactions (the caller is always known at
invocation), keeping the per-(user,agent) usage projection meaningful without
a sentinel id or a new cost line.

> **Proposal (still open):** step-in approval (ADR-0054) has no single owner to
> approve, so collective agents are **approval-exempt** — they are the
> platform's own machinery (the front door, the builder), exactly the agents
> you never want gated behind one person's click. The two listing JOINs that
> assume an owner (`handleListAgents`, `loadAgent` in handlers_core_agents.go
> both `JOIN partners p ON p.id = a.owner_partner`) must become LEFT JOINs or
> they will silently drop every collective agent from `/v1/agents`.

### 7. Out of scope

Per-partner personalization of the core agents (e.g. Sam's own concierge
instructions diverging from the collective default) was raised and deliberately
deferred — it gets its own ADR if it's ever wanted; nothing in this scope model
forecloses it.

## Consequences

- The personal surfaces tell the truth: a partner's "Your agents" is the agents
  that partner actually authored, never the platform's furniture.
- Tenant isolation (ADR-0014) is preserved — `collective_id` stays mandatory;
  the only thing that goes NULL is the *intra*-tenant owner, and a partial
  unique index keeps names unique within the collective scope.
- The `JOIN partners` assumption is the sharp edge: it must move to LEFT JOIN
  everywhere `/v1/agents` and `loadAgent` feed, or collective agents become
  invisible to the very console meant to manage them. Called out so the
  implementer hits it on purpose, not in a bug report.
- ADR-0095 depends on this: it needs the collective scope to exist before it can
  store canonical templates there.
- ADR-0096 consumes this: collective agents appear in the directory as
  collective-scoped entries, under no partner.
- If a collective ever wants a *partner* to formally own a platform agent (e.g.
  a paid concierge), that is a re-scope (`collective` → `partner`), not a new
  table — the column carries it.
