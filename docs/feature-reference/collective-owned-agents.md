# Tutorial 50: Collective-owned agents (ADR-0094)

Every agent up to now has been **partner-owned**: it lives in a workspace and
its `owner_partner` is a person. But the platform's own fixtures — the
**Concierge** (the front door), the **Agent Builder**, and the
**onboarding-guide** — aren't anyone's published work. They're platform
machinery. Seeding them as Kai's was a convenience that leaked: they showed up
in Kai's personal "Your agents" list as though Kai authored them.

This tutorial covers the fix: a **collective owner-scope**. An agent is owned
**either** by a partner (today's model, unchanged) **or** by the collective — in
which case it has no `owner_partner` and no workspace home. It belongs to the
tenant, and it's managed in the admin console.

The automated twin is [`tests/e2e/50-collective-owned-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/50-collective-owned-agents.sh).

## Why

The personal surfaces should tell the truth: a partner's "Your agents" is the
agents that partner actually authored, never the platform's furniture. The three
fixtures move to the collective; they vanish from every partner's personal
lists and are managed by a collective admin.

`tell-me-a-joke` and `tell-me-a-secret` do **not** move here — they become
seeded-per-partner templates under [ADR-0095](../architecture/adr/0095-seeded-template-agents-copy-on-create.md).

## How it works

[ADR-0094](../architecture/adr/0094-collective-owned-agents.md) adds an
`owner_scope` column to `agents`, mirroring `integrations.owner_scope`
(ADR-0086):

- `owner_scope` is `'partner'` or `'collective'`. A CHECK ties it to ownership:
  **partner ⇒ `owner_partner` and `workspace_id` both NOT NULL; collective ⇒
  both NULL.**
- `collective_id` stays NOT NULL on every row — tenant isolation
  ([ADR-0014](../architecture/adr/0014-multi-collective-tenant-isolation-in-code.md))
  is never relaxed. A collective agent is collective-**owned**, not
  collective-**less**.
- Names stay unique: partner agents keep `(collective_id, owner_partner, name)`;
  collective agents get a partial unique index on `(collective_id, name)`.

### They leave every partner's personal surfaces — for free

- **`/me` "Your agents"** reads `/v1/workspaces/<me>/agents`, which is
  workspace-scoped. A no-workspace agent simply isn't in the list. No filter
  needed.
- **`/me` "Your presence"** filters by `owner_username == me`. A collective
  agent has no owner username, so it drops.

### They are managed in the admin console

The admin **Agents** tab splits into two sub-tabs, fed by `owner_scope`:

- **Collective agents** — the new collective-owned set. Create / edit / withdraw
  here, as a collective admin.
- **User agents** — today's flat list of partner-owned agents + owner,
  preserving the current oversight view exactly.

The management affordances render behind an `IsCollectiveAdmin` **display hint**
only ([ADR-0091](../architecture/adr/0091-collective-instances-bind-admin-only.md)'s
contract): the web hints, the **registry decides**.

### The management permission

A new registry-checked slug — **`agent:manage_collective`** — is granted to the
`collective.admin` role (the exact migration shape of `integration:manage` /
`collective:admin`). The registry enforces it on create/edit/withdraw of a
collective-owned agent. Partner-owned agents keep their workspace-scoped
`agent:create`/`agent:edit`/`agent:delete` gates — unchanged.

### The sharp edge: LEFT JOIN

`/v1/agents` and `loadAgent` used to `JOIN partners ON p.id = a.owner_partner`.
A collective agent has a NULL `owner_partner`, so an inner join would **silently
drop it** from the very console meant to manage it. Both became LEFT JOINs, and
the response carries `owner_scope` with a null/absent owner for collective
agents. (Called out in the ADR so the implementer hits it on purpose.)

### Billing: cost follows the caller

A collective agent has no partner owner, but `owner_partner` is the
denormalised key on `interactions` and `usage_aggregates`. **Decided rule:** a
collective agent's interactions are billed to **the partner who invokes it** —
the caller is always known at invocation. The gateway stamps the *calling*
partner as `owner_partner` on the interaction/usage rows, so the
per-(user, agent) usage projection stays meaningful without a sentinel id.

### Approval exemption

The step-in approval gate ([ADR-0054](../architecture/adr/0054-fr31-interaction-approval-gate.md))
has no single owner to approve a collective agent's parked interaction — and
these are exactly the agents (the front door, the builder) you never want gated
behind one person's click. So collective agents are **approval-exempt**: the
FR31 gate applies to partner-owned agents only.

## See it (T50.1–T50.8)

Collective admin list of collective-owned agents, with template badges.

![Collective admin list of collective-owned agents, with template badges](images/collective-owned-agents-admin-agents-collective.png)

Admin edit page for a collective-owned agent.

![Admin edit page for a collective-owned agent](images/collective-owned-agents-adminagent.png)

Nominate for collective ownership form with singleton or template choice.

![Nominate for collective ownership form with singleton or template choice](images/collective-owned-agents-promote.png)

Nominations page for partner and agent nominations.

![Nominations page for partner and agent nominations](images/collective-owned-agents-nominations.png)

1. **T50.1–T50.2** — `/v1/agents` lists the Concierge as
   `owner_scope='collective'` with an **empty owner** (the LEFT JOIN kept it).
2. **T50.3** — the Concierge is **absent** from Kai's own workspace agent list
   (no workspace home).
3. **T50.4–T50.5** — Kai (a collective admin) may **edit** the Concierge;
   Noor (a plain partner) is **refused 403** — the workspace `agent:edit` does
   not apply to a collective agent.
4. **T50.6–T50.7** — Noor interacts with the Concierge; the `interactions` row
   stamps **Noor** as `owner_partner` (cost follows the caller).
5. **T50.8** — with `requires_approval` forced on, the Concierge interaction
   still runs synchronously (not parked) — **approval-exempt**.

## What's deliberately out of scope

- **Per-partner personalization** of the core agents (e.g. Sam's own Concierge
  instructions) — deferred to its own ADR; nothing here forecloses it.
- **Re-scoping** a collective agent to a partner (e.g. a paid concierge) is a
  column flip (`collective` → `partner`), not a new table — the model carries
  it.
