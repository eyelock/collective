# 0098 — Opened-context ownership and agent context pages

- Status: Accepted
- Implementation: Implemented
- Date: 2026-06-07
- Builds on: ADR-0073 (Screen 2 — a context, opened), ADR-0094 (collective-owned agents), ADR-0096 (context directory)
- Amends: ADR-0096 (the surface contract around an *opened* context)
- Relates: ADR-0095 (held — seeded template agents make same-named agents across owners the norm, not the edge)

## Context

ADR-0096 split **Network** (curate my relationships) from **Directory** (find a
context to open) but left open which section *owns* a context page once it is
open. Dogfood (2026-06-07) surfaced both halves of that gap:

**Opening a person from the Directory highlights Dashboard.** The
`/people/{handle}` handler hardcodes `Section: "home"`, and the page's only back
affordance is a literal "← Dashboard" — there is no way back to the Directory
the user actually came from. The page predates 0096: it still self-describes as
"the destination the home footer links to", which is no longer the main door.

**Opening an agent from the Directory 404s.** Directory agent rows link to
`/people/{agent-name}` ("the same context destination" per the template
comment), but `contextFor` resolves handles via `/v1/members` only — an agent
name renders the "unknown person" page. Worse, the link is **ambiguous by
construction**: agent names are unique per *owner* (`UNIQUE (collective_id,
owner_partner, name)`), not per collective — two partners can each own a
`research-bot`. Only collective-scoped agents are collective-unique
(ADR-0094's partial index). This violates 0096 §3's own rule — *a directory
lists what you can open, nothing else* — for every agent row.

## Decision

### 1. An opened context is provenance-aware, via a closed enum token

A context page can be reached from the Directory (find someone), from Network
(manage a relationship), or from the Dashboard's quick-links. Hardcoding any
one owner mislabels the other two, so the page carries its provenance:

    /people/{handle}?from=directory|network|home

The token is validated against a **hardcoded allow-list** and selects from a
**server-side map** of `{sidebar Section, back label, back href}`. The
query value itself never reaches an `href` or a redirect — an unrecognised or
absent token degrades to the default — so the parameter is
injection/open-redirect-safe by construction. A URL-valued return
parameter is deliberately not used.

**Default owner is the Directory** (`Section: "directory"`, "← Directory"):
0096 makes it the canonical surface listing every openable context, so it is
the honest "up" when provenance is unknown (direct links, bookmarks,
notifications). Within-page navigation (medium chips, anchors) carries `from=`
through, so filtering does not reset provenance.

Alternatives considered: *Directory owns it unconditionally* (stateless, but
mislabels Dashboard/Network arrivals — both remain real entry points);
*move the URL under `/directory/{handle}`* (most literal, most churn, and still
single-owner). Provenance was chosen as the faithful option at the cost of one
validated token.

### 2. Agent contexts are their own surface, keyed like the data

Agents get a real opened-context page — the agent twin of Screen 2 — at a URL
that mirrors the database's unique keys exactly:

    /agents/{owner}/{name}        partner-owned   (collective_id, owner_partner, name)
    /agents/collective/{name}     collective-owned (collective_id, name), ADR-0094

Readable, no UUIDs, unique by construction, and it reads as attribution
("research-bot, by dana"). `collective` becomes a **reserved owner segment**
(it cannot be claimed as a username). The page shows the agent's identity
(name, owner — linking to the owner's people context — or the collective badge,
description) and every collaboration between the caller and **this** agent:
questions, reviews, consultancies and asks all carry `agent_id`/`agent_name`
in their rows; tasks match on the agent assignee. An unknown owner/name pair
renders the graceful unknown page with an honest 404 (NFR10 symmetry with
`/people`).

`/people/{handle}` stays **members-only** with its honest 404. Directory agent
rows link to the new URL — restoring 0096 §3 (every offered link resolves) for
the agent half of the list.

## Consequences

- The sidebar tells the truth on an opened context: Directory arrivals
  highlight Directory, Network arrivals Network, Dashboard arrivals Dashboard —
  and every page has a way back to where the user came from.
- Link emitters tag themselves (`?from=directory|home|network`); untagged links
  cost nothing and read as Directory-owned.
- Agent rows in the directory stop 404ing, and agent context URLs survive
  ADR-0095's seeded same-named agents because the owner is in the path.
- `collective` is reserved as a username from here on (enforced where usernames
  are minted; collision would shadow collective-agent URLs).
- Validated tokens are the established pattern for return navigation.
