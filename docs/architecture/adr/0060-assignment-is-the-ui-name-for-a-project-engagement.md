# ADR-0060: "Assignment" is the UI name for a project engagement

**Status:** Superseded by ADR-0077
**Implementation:** Implemented — Phase 4 Track B Step 6 (Network / Assignments / Invitations unified); the renamed engagement container has since dissolved entirely (ADR-0077, migration `20260604163748`).
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** ADR-0077 — the project-engagement container dissolves into 2-party projects, so there is nothing left to rename.

## Context

The word **"engagement"** is overloaded across the product, and on the
`/engagements` page the overload is confusing:

1. **Engagement *level*** — the interaction spectrum: probe / assistant / question
   / review / consultancy (ADR-0044). This is the dominant, customer-facing meaning.
2. **Project *engagement*** — the FR5 unit of work a Contractor is graduated into
   as an Associate, and the lifecycle object FR77 concludes to cascade-revoke
   shared agents. Backed by the `project_engagements` table + `/v1/.../engagements`
   routes (ADR-0044 grew this from the same noun).
3. A third, looser use in the dashboard nav ("Your engagement queue") that means
   sense 1.

A Partner reading "graduate a contractor into an engagement" next to an
engagement-*level* selector cannot tell which "engagement" is meant. The two are
unrelated concepts that happen to share a word.

This also surfaced two adjacent UX problems on the same page (the redesign that
prompted this ADR, but not themselves architectural decisions):

- The Contractor→Associate→Partner progression (ADR-0047) was implicit; the
  graduate form failed with a 400 if no Contractor edge existed.
- The card made you type a member's name twice (graduate, then share) and
  hand-type an agent UUID to share.

## Decision

**Rename the project-engagement concept to "Assignment" in the UI only.**

- **UI surface renames:** the web route `/engagements` → `/assignments` (with all
  sub-routes), the nav label, the page title, the `Section` key, the template
  (`assignments.html`), and all user-facing copy. The old `/engagements` URL
  301-redirects to `/assignments` so bookmarks and pre-rename tutorials still land.
- **The backend does NOT rename.** The table stays `project_engagements`, the
  registry routes stay `/v1/workspaces/{slug}/engagements` and
  `/v1/engagements/{id}/...`, the outbox event types stay `engagement.created` /
  `membership.graduated` / `engagement.concluded`, and the RBAC permissions stay
  `engagement:create` / `engagement:revoke`. The web layer translates: an
  `/assignments` action proxies to the unchanged `/v1/.../engagements` endpoint.

**Why UI-only and not a full rename:**

- A data-layer rename (table, columns, event types, permission slugs, the
  `engagement.associate` role) would be a wide, irreversible migration touching
  the meter/logger/notifier projections and every consumer of those event types —
  cost far out of proportion to a vocabulary fix. The collision hurts
  *comprehension*, which lives entirely in the UI.
- Keeping one translation point (the web handlers) is cheaper to hold correct
  than renaming a noun that ADR-0044/0047 threaded through the whole backend.
- The mapping is recorded here so the UI⇄backend term gap ("Assignment" =
  `engagement`) is documented rather than tribal knowledge. New backend reads
  added for this step (e.g. `GET /v1/engagements/{id}/associates`) keep the
  backend noun.

**Supporting changes shipped in the same step (mechanics, not new architecture):**

- A new read, `GET /v1/engagements/{id}/associates`, lists the members graduated
  into an assignment independent of any agent share, so the redesigned card can
  render one row per Associate and hang share actions off it (agent picker + level
  — no re-typed name, no UUID, reusing the Step-4a `/v1/members` picker pattern).
- The graduate control offers only Contractor-tier network edges, surfacing the
  "add them as a Contractor first" prerequisite positively instead of as a 400.
- Invitations fold into the Network page (create form + pending list); the
  standalone nav item and `/invitations` GET are retired (the GET redirects to
  `/network`).

## Consequences

- **One vocabulary in the UI:** "engagement" now means only the interaction level;
  "assignment" means the unit of contractor work. The dashboard's "Your engagement
  queue" header is left as-is — it correctly refers to sense 1.
- **A documented term gap.** Anyone reading backend logs/events/SQL sees
  "engagement"; anyone in the UI sees "assignment". This ADR is the Rosetta stone;
  the web handler comments point back here.
- **No migration, no data change** — the rename carries zero schema risk and is
  fully reversible by editing the web layer.
