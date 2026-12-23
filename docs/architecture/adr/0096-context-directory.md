# 0096 — Context directory

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-07
- Builds on: ADR-0073 (contexts over one stream), ADR-0077 (tiers — Partners / Associates / contacts), ADR-0094 (collective agents appear as collective-scoped entries)
- Relates: this ADR owns the durable resolvable-only rule

## Context

The dashboard's "Open a context →" footer (home.html, fed by `distinctPeople`
in handlers_collab.go ~line 212) lists every counterparty that appears in the
caller's stream — partners and agents alike, drawn straight from interaction
history (collab.go: an answered ask sets `With` to the agent's name). It is a
cramped strip of inline links at the bottom of the dashboard, and it has two
faults.

**It is the wrong shape.** "Open a context" deserves its own surface, split by Partners, Associates and Agents or as one filterable list. A row of names with no structure does not scale and does not let
you find the person or agent you actually want.

**It serves links that 404.** Because the list is built from raw history, a
counterparty that no longer resolves still renders a link. For
example, a deleted agent, `poem-of-the-day-e2e`, that answered an ask once: its
name persists in interaction history, so the footer renders
`/people/poem-of-the-day-e2e`, which `handleContextPage` correctly returns 404
for (the agent is gone). History is not a directory — a directory must list
things you can actually open.

## Decision

### 1. A first-class directory surface

Promote "open a context" from a dashboard footer to its **own surface**: a
directory of the people and agents you can open a context with. It is read-side
over the same sources the stream already resolves (no new write model).

### 2. A single list with tier/type filters (not separate tabs)

> **Proposal (the chosen shape, with rationale):** one list with **filters**
> for tier/type (Partners / Associates / Agents), **not** three hard tabs.
> The single filtered list is proposed because:
> - It matches the house style established by the admin console and `/me` —
>   filters/chips over one body, not parallel panels that drift (the ADR-0092
>   "one surface" lesson: a zone rendered three times diverges three ways).
> - A context is a context regardless of who is on the other side (ADR-0073's
>   whole premise is *one* stream of collaborations); fragmenting the directory
>   into three lists re-introduces the silos ADR-0073 collapsed.
> - It degrades gracefully: a collective with two Associates and one agent reads
>   as a short list, not three mostly-empty tabs.
>
> Tiers come from ADR-0077: **Partners** (full members), **Associates** (durable
> network edges), and **Agents** (the things you can ask). Contractor *cards*
> (ADR-0077: contacts, not users, not openable contexts) are **not** in this
> directory — they have no context to open; they live on the Network page where
> they belong. The filter is a view over one list; the default view is
> everything, tier shown as a badge per row.

### 3. Only RESOLVABLE entities appear

The directory lists an entity **only if it currently resolves** — a partner who
exists and is viewable, an agent that exists and is not withdrawn. The
deleted-agent class of link dies here by construction: the directory is built
from the live registry (partners, agents, network edges), **not** from
interaction history, so a name that no longer resolves is simply absent. This is
the durable rule: *a directory lists what you can open, nothing else.* `/people/{handle}` keeps its honest 404 for
direct/stale links (NFR10 — unviewable and nonexistent stay indistinguishable),
but the directory never *offers* a dead one.

### 4. Collective agents appear as collective-scoped entries

Collective-owned agents (ADR-0094) appear under the **Agents** filter as
collective-scoped entries — labelled as the collective's, under no partner.
They are openable contexts (you can ask the Concierge); they just have no
human owner to attribute them to.

### 5. Relationship to the existing Network page

This is the load-bearing trade-off, so it gets its own decision rather than a
hand-wave. The **Network** page (handlers_network.go, network.html) is **not**
this directory and must not be folded into it. Network is the caller's *private
rolodex*: contractor **cards** (contacts who are not users — ADR-0077, no
context to open), their durable **Associates** with per-edge private
annotations and message threads, and the bring-on-board / annotate / remove
**management actions** on those edges. It is a place you *curate relationships*,
scoped to you. The directory is a place you *find a context to open*, scoped to
what the collective can currently serve you — partners, your associates, and
agents — read-only, no management verbs.

The trade-off considered:

- **Extend Network into the directory** (rejected): Network's spine is the
  rolodex/associate-management model — cards that are deliberately *not*
  openable, edges with private notes, mutating actions. Bolting a read-only
  find-a-context list onto it would either drag contractor cards into a surface
  where they have no context to open (a regression of ADR-0077's "a contact is
  not a user") or split Network into two unrelated halves under one nav item —
  the exact two-things-in-one-zone failure ADR-0092 warns against. Network also
  shows only *your* associates and *your* cards; the directory must surface
  *every* openable context including agents you don't own and the collective's
  own agents, which Network has no model for.
- **A new surface** (chosen): the directory is its own page (proposed nav:
  reuse/relabel the home footer's intent as a top-level destination). Network
  stays exactly what it is. They link to each other — a directory row for an
  Associate can deep-link to that edge on Network; a Network associate row can
  deep-link to their context — but neither owns the other's job.

Net: **Network = curate my relationships; Directory = find a context to open.**
Different jobs, different scopes (mine-private vs. collective-resolvable),
different verbs (manage vs. open). Separate surfaces, cross-linked.

## Consequences

- "Open a context" graduates from a fragile history-fed footer to a real,
  filterable surface — the dashboard footer either links to it or is retired in
  favour of it (decide at implementation).
- The deleted-counterparty 404 class is gone by design, not by patch: a
  directory built from the live registry cannot offer a name that no longer
  resolves.
- ADR-0077's tiers become visible as the directory's organising axis (Partners /
  Associates / Agents), and contractor cards stay firmly on Network — the
  contact-vs-context distinction is preserved on screen.
- ADR-0094's collective agents have a home in the directory under no partner.
- Network is untouched in scope — its rolodex/associate model is left intact, and
  the two surfaces cross-link rather than merge.
