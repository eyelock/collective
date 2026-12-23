# 0099 — Relationship-scoped associate visibility

- Status: Accepted
- Implementation: Implemented — PR #201; registry caller-scoped `/v1/members` + new `/v1/members/names` + shares-only `/v1/agents`/ACL rung filter + container gates; gateway initiation guard (`visibility_client.go`) + `partnerOnly` forums; web names read + member-session route gates; E2E ch52 + tutorial
- Date: 2026-06-07
- Builds on: ADR-0077 (Associates are durable, introducer-owned edges), ADR-0096 (context directory — whose own text already scoped it to "your associates"), ADR-0098 (provenance-aware person/context pages)
- Relates: FR69 (profile visibility) — this ADR adds *relationship* scoping on top of FR69's privacy flag; ADR-0089 (party-guard consolidation) — the gateway guard introduced here follows that pattern

## Context

ADR-0077 made an Associate a durable, person-level relationship **owned by an
introducer**: the trust crossing is *a Partner vouches for this person*, not
*the collective admits a member*. The introduction ladder — contact → bring on
board → associate → nominate → Partner — is the only route by which an
Associate's standing in the collective grows.

The implementation drifted past that model in both directions:

- **Partner side.** The directory (ADR-0096) renders **every** associate in the
  collective to every partner, with an open-a-context action. For
  example, logged in as Kai, the Directory's Associates tab lists Alex,
  Hana and Ravi — all introduced by Priya, none with any relationship to Kai —
  while Kai's own Network page correctly shows "My Associates 0". ADR-0096 §5
  itself scoped the directory to "partners, **your** associates, and agents";
  the implementation reads `/v1/members` and shows everyone's.
- **Registry side.** `GET /v1/members` (registry/partners.go) is caller-blind
  apart from FR69's private-profile filter. Any authenticated member — partner
  *or associate* — can list the whole collective.

Three things are wrong with that:

1. **It bypasses the ladder.** A partner cold-contacting another partner's
   associate sidesteps the introduce-and-vouch crossing that ADR-0077 made the
   only door.
2. **It leaks the rolodex.** Who a partner works with is their business asset.
   Surfacing their associates collective-wide publishes it.
3. **It makes associates members-lite.** An associate was invited to help a
   specific partner, not to browse — or be browsed by — the collective.

## Decision

### 1. One visibility rule, applied symmetrically

A member **A** can see an Associate **B** iff:

- **A introduced B** (holds the `network_membership` edge — durable, so an
  introducer's associates never vanish between projects, matching what Network
  already shows), or
- **A and B currently share an active project** (B was pulled into ongoing work
  that includes A), or
- **A and B are associates of the same introducer** — one Partner Bubble (§5).

Otherwise B **does not exist for A**: no directory row, not counted in the
directory's tab badges, `/people/{handle}` does not resolve, no context can be
opened. The same rule governs what an associate sees looking out: their
introducer, the partners on their active projects, their bubble-mates, the
agents shared with them — nothing else. Partner↔Partner visibility is
unchanged (collective-wide, FR69 privacy still applies).

### 2. Initiation follows visibility; only Partners mint containers

Within their visibility set, an Associate has **full working agency**: they can
initiate a Question, a Task, a Review, a turn — addressed to their introducer,
to partners they share an active project with ("I'm working with you, I can ask
you stuff"), and to agents shared with them. Vouched-in help that cannot ask a
question is useless; the interaction primitives are what they are *there for*.

What an Associate can never do is **mint or grow a container**:

- **No project creation.** Projects are partner-created; the introducer pulls
  the associate in.
- **No ladder verbs.** No rolodex, no bring-on-board, no nominations — growing
  the collective's edges is the introduction ladder, and the ladder belongs to
  Partners.

Outside the visibility set there is no initiation in either direction toward an
associate — for the associate, the route to new reach is through their
introducer; for an unrelated partner, the route is through *theirs* (ask the
introducer for an introduction, i.e. a shared project).

### 3. Lapse freezes; it does not erase

When the shared project closes, visibility lapses with it — the same shape as
ADR-0077's "shares die with the project, membership stays as history":

- Shared interaction history stays **readable on both sides**, and names keep
  resolving in rendered history (no reintroduction of the dangling-counterparty
  class ADR-0096 killed).
- Neither side can add a turn to those contexts or open anything new.
- Re-engagement is a new project via the introducer, with fresh grants. That
  friction is deliberate and consistent with ADR-0077 §3.

### 4. Enforcement is server-side; web renders what it is given

Hiding rows in the web template would make associates *hidden*, not *private* —
any direct registry call still leaks. So:

- **Registry**: `GET /v1/members` becomes caller-scoped. Partner rows are
  returned as today (FR69 filter only); associate rows are filtered to the
  caller's introduced edges + active-project co-members. The same scoping
  applies to any other read that returns member rows.
- **Gateway**: context initiation gets a party guard (the ADR-0089 pattern —
  `s.parties`, never local SQL): reject opening when the counterparty is
  outside the caller's visibility set — both directions. Responding within an
  existing live context stays allowed. Container verbs (project create,
  member/share grants, ladder verbs) are partner-only — registry-enforced.
  Forum routes are
  Partner-only except the discussion-scoped reads/replies, which admit a
  drawn-in participant (`partnerOrParticipant`); the mention resolver applies
  the draw-in rule in the forum store (forum-domain data, deliberately local —
  the per-message fan-out to the registry isn't an authz guard).
- **Web**: `directoryEntries` and the person/context pages render the
  registry's answer without further filtering. Tab counts come out per-viewer
  automatically.

**`collective:admin` gets NO relationship bypass in the directory.** The
directory is a *relational* surface — "the contexts I can open" — so an admin
browsing it is acting as a Partner, not a steward: they see their own
relationships like anyone else (an admin who introduced nobody and shares no
project sees zero associates). What `isAdmin` still relaxes is FR69
*profile*-privacy only (admins may see a private partner's row), not the
ADR-0099 relationship scope. Stewardship over the full membership — the
"see everyone" view — belongs on a dedicated Collective Admin surface
(`/v1/admin/members` already exists for the data; the screen is its own
ADR), not bolted onto the front-door directory.

### 5. Defaults reviewed and settled (2026-06-07)

- **Co-associates: the Partner Bubble.** Associates sharing the same
  introducer form one bubble and **can see and contact each other** on the
  platform — no shared project required (Hana and Ravi, both Priya's, just
  can). **Cross-bubble associates stay walled**, even as co-members of the
  same N-party project: rosters render them, but contact is partner-mediated.
  (This wall is provisional and will be revisited against real use.)
- **An associate's directory** therefore contains: their introducer, the
  partners on their active projects, their bubble-mates, and the agents shared
  with them — exactly their openable set. Cross-bubble co-members render in
  project context (rosters, turns, history) but are not directory rows.
- **Collective-scoped agents** (ADR-0094): not visible or openable to
  associates unless a partner shares them into one of the associate's projects
  via `project_shares` — shares remain the only grant mechanism for
  associates.
- **Forums: no surface, but participation.** Associates never get the forum
  surface — no browsing, no listing, no starting discussions. They **do
  participate** in discussions they are drawn into. The draw-in is the **quick
  intro** ("Hana could do this much better than me"): a Partner @mentions
  **their own associate** — frictionless for the introducer, recorded as a
  durable `discussion_participants` row scoped to that one thread (read,
  reply, notifications; it appears in their participating list). Mentions of
  anyone else's associates (or former members) silently resolve to nothing —
  cross-bubble quick intros may later be allowed **with the introducer's
  approval**, not yet. The web mention picker only offers mentions that can
  land: partners plus the caller's own associates (`introduced_by_me`).
- **Member-adds are the introducer's control** (confirmed): the introducer can
  nominate them up to Partner, or the associate finds another partner IRL who
  brings them on board themselves; the Collective may revisit later.

## Consequences

- The Directory becomes honestly per-viewer: Kai's Associates tab shows 0 until
  Priya pulls an associate into shared ongoing work — and the Directory and
  Network pages stop telling contradictory stories.
- A partner's rolodex stops being collective-public; the introduction ladder is
  the only way an associate's reach grows.
- `/v1/members` changes meaning from "the collective's member list" to "the
  members you can see" for non-admin callers. Existing consumers (web
  directory, names resolution) must be audited: directory inherits the filter
  by design; history-rendering name resolution must *not* go through the
  filtered read (rule 3).
- New gateway party guard on context initiation — both directions — lands in
  the consolidated guard layer (ADR-0089), not handler-local checks.
- E2E + tutorial updates ride the implementation (standing rule): the
  associate-visibility behaviour gets a chapter exercising both the partner
  view and the associate view.
