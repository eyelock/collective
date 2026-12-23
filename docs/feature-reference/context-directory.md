# Tutorial 49: Context directory (ADR-0096)

The dashboard has always had a quiet strip at the bottom — **"Open a context →"** — listing the people and agents you'd recently dealt with. It was fed from your interaction history, which gave it two faults: it was a shapeless row of names that didn't scale, and because history outlives its counterparties, it could offer a link to someone (or some agent) that no longer exists — a click straight into a 404.

This tutorial covers the **context directory**: that footer promoted to a first-class surface at **`/directory`** — one filterable list of every context you can actually open, built from the live registry so a dead link can't appear by construction.

The automated twin is [`tests/e2e/49-context-directory.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/49-context-directory.sh).

Person page for Jo with public agents, Book time and Start something.

![Person page for Jo with public agents, Book time and Start something](images/context-directory-person.png)

Agent context page with Ask this agent and the shared history.

![Agent context page with Ask this agent and the shared history](images/context-directory-agentctx.png)

## Why

A directory must list **what you can open, nothing else**. The old footer was built from history, so it listed what you *had* opened — including a deleted e2e agent whose name lingered in the interaction log. The cure isn't a filter bolted onto the old data source; it's a different source. The directory reads the **registry** — members and live agents — so a name that no longer resolves is simply absent. There is nothing to patch: the 404 class is gone by design ([ADR-0096](../architecture/adr/0096-context-directory.md) §3).

## How it works

Directory of partners, associates and agents with filter tabs.

![Directory of partners, associates and agents with filter tabs](images/context-directory-directory.png)

The page at `/directory` assembles two registry reads into one list:

- **People** from `/v1/members` — every visible member, each carrying a **tier** ([ADR-0077](../architecture/adr/0077-contractors-are-contacts-associates-are-durable-assignments-dissolve.md)): a full member reads `partner`, a durable network edge reads `associate`. The tier is the directory's organising axis, and it comes from the registry's member data — never inferred from history.
- **Agents** from `/v1/agents` — every live (non-withdrawn) agent. A withdrawn agent has already fallen out of this read, so it can't reach the list.

Each row links to its opened context and wears a badge for its tier/type. People open at `/people/<handle>`; agents open at `/agents/<owner>/<name>` — owner-qualified because agent names are only unique per owner — with collective-scoped agents under the reserved segment `/agents/collective/<name>` ([ADR-0098](../architecture/adr/0098-opened-context-ownership-and-agent-contexts.md)). Every link tags `?from=directory`, so the opened page highlights Directory in the sidebar and its back link returns here; arriving from Network or the dashboard tags (and returns) accordingly, and an untagged link reads as Directory-owned. The whole thing is **one list with filters, not three tabs** — the house style established by the admin console and `/me`, and the [ADR-0092](../architecture/adr/0092-integrations-tab-one-shared-surface.md) "one surface" lesson (a zone rendered three times diverges three ways). The filter is a view over one body; the default is everything.

| Filter | Shows |
|---|---|
| **All** | every member and every live agent |
| **Partners** | full members |
| **Associates** | durable network edges ([ADR-0077](../architecture/adr/0077-contractors-are-contacts-associates-are-durable-assignments-dissolve.md)) |
| **Agents** | every live agent — partner-owned (shown *by* its owner) and collective-scoped ([ADR-0094](../architecture/adr/0094-collective-owned-agents.md), under no partner) |

Names and handles only — never a UUID (the standing product rule).

### Directory vs Network

These are **different jobs** and stay separate surfaces ([ADR-0096](../architecture/adr/0096-context-directory.md) §5):

- **[Network](./contractor-network.md)** is your private rolodex — contractor **cards** (contacts who aren't platform users, so they have no context to open), your durable Associates with private notes, and the management verbs (bring on board / annotate / remove). It's where you **curate relationships**, scoped to you.
- **Directory** is where you **find a context to open** — read-only, scoped to what the collective can currently serve. No management verbs; contractor cards stay on Network, because a contact isn't an openable context.

They cross-link — a directory row deep-links to a person's context, and Network points back — but neither owns the other's job.

## See it (T49.1–T49.6)

**Expected (T49.1–T49.3):** `/v1/members` returns a `tier` on every row — Kai reads `partner`, Alex (Sam's durable bookkeeper Associate) reads `associate`, and no row is ever blank. This is the badge axis the directory renders.

**Expected (T49.4):** a freshly seeded live agent appears in `/v1/agents` — the source the directory reads.

**Expected (T49.5–T49.6):** withdraw that agent, and it **vanishes** from `/v1/agents` immediately — so the directory never offers it. `/people/<handle>` still returns an honest 404 for a stale direct link ([NFR10](../architecture/adr/0096-context-directory.md): unviewable and nonexistent stay indistinguishable), but the directory never *hands you* a dead one.

## What's deliberately not here

- **Collective-agent management** — the directory only *lists* collective-scoped agents; creating/editing/withdrawing them lives in the admin console ([ADR-0094](../architecture/adr/0094-collective-owned-agents.md)).
- **Server-side search** — the directory has a client-side name filter over the rendered list; a paged server-side search is the named follow-up when the list outgrows one render.
- **owner_scope** is read defensively: until [ADR-0094](../architecture/adr/0094-collective-owned-agents.md) lands, every agent reads as partner-owned, and the page degrades gracefully rather than depending on a field that isn't there yet.
