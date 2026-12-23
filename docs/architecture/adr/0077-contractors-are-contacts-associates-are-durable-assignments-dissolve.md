# ADR-0077: Contractors are contacts, Associates are durable — assignments dissolve into 2-party projects

**Status:** Accepted — **amended by ADR-0120** (adds the collective-direct **Partner** on-ramp alongside the personal Associate-from-card path; the Partner lane creates no introducer edge).
**Implementation:** Implemented — `contractor_cards` + `project_shares` landed and the engagement container retired (migrations `20260604163748_contractor_cards_project_shares_retire_engagements`, `20260606130000_drop_engagement_scope`); registry `contractor_cards_store.go`; `/v1/engagements` routes and web `/assignments` removed (Phase 5 C7).
**Date:** 2026-06-04
**Supersedes:** ADR-0060 (nothing left to rename); ADR-0047 **in part** — the project-engagement mechanics (§4, §5, and the graduate/conclude rows of §6). The single-actor model, the `network_membership` edge, and the nomination path stand.
**Relates:** ADR-0045 (projects), ADR-0048 (invitations & member identity), ADR-0049 (cost
attribution), ADR-0069 (self-named activation), ADR-0073 (one collaboration primitive),
ADR-0074 (handling dial)

## Context

The built `/assignments` model contradicts the PRD personas, in four ways:

1. **Full Partners appear as "Contractors."** Network-add (`POST /v1/workspaces/{slug}/network`)
   only accepts existing collective members, so the only people a Partner can put in their
   rolodex are fellow Partners — who the UI then offers to "graduate" to Associate, a rung
   *below* the standing they already hold. Technically coherent (tier is edge-scoped,
   ADR-0047), semantically absurd on screen. The PRD's Contractor is Dev the florist:
   *"a curated reference, not a platform user in any meaningful sense"* (Journey 5).
2. **Associate status is engagement-scoped and auto-reverts.** Graduation grants
   `engagement.associate` per engagement and conclude falls the edge back to `contractor`.
   But the relationship the PRD describes (Journey 4, Alex the bookkeeper) — and the one a Partner
   actually maintains — is *durable*: brought on board once, pulled into work repeatedly,
   removed only deliberately.
3. **Conclude & revoke leaks.** The conclude transaction revokes `engagement_shares` ACLs
   and `scope_type='engagement'` roles — but an Associate added to a *project*
   (`scope_type='project'`, no tier check in `handleAddProjectMember`) keeps that membership
   after conclusion. Journey 4's own requirement — *"access begins and ends with the
   engagement"* — is broken the moment an Associate touches a project.
4. **The container is redundant.** `project_engagements` is a hand-rolled 2-party work
   container built before ADR-0073 named the parties dial. Under ADR-0073, "I give my
   associate some work from me" is simply a **2-party project** — the same primitive with
   the dial at 2. Keeping a third noun ("Assignment") for it forced ADR-0060's rename and
   left "graduate" meaning two unrelated things (deepen a collaboration, ADR-0074; promote
   a network edge, ADR-0047).

## Decision

Access rides on the work; the relationship rides on trust.

### 1. A Contractor is a contact card, not a user

The rolodex entry *is* the profile material (FR8: availability, skills, contact) plus the
Partner's private annotation (FR6). It carries **no identity, no credentials, no ACLs —
ever**. Cards are created free-form by the Partner; existing collective members are **not**
offered as contractors (Partner↔Partner collaboration is what projects are for,
ADR-0045/0073).

This revisits ADR-0047's rejected alternative ("contractor as profile-only record"). The
rejection rationale was that FR78 messaging and metering need a real identity — but a
contractor who never acts on the platform meters nothing, and FR78 contact is *outbound*
(the card's contact field; channel via the Partner's integrations, ADR-0070). Identity
creation moves to the moment it is needed: bring-on-board.

### 2. An Associate is a durable, person-level relationship

One threshold crossing — **bring on board**: the FR72 invite (ADR-0048/0069, reused
unchanged) mints the `partners` row + member identity, and creates the
`network_membership` edge at `tier='associate'`. FR64's "graduate a Contractor to
Associate" *is* this crossing — card becomes person.

- The edge **persists across projects**. No per-engagement role, no automatic fallback.
  Finishing work never demotes anyone.
- The Associate is pulled into projects as `project.member` (existing mechanism) — 2-party
  ("work from me") or N-party (helping several Partners) alike.
- **Removal is a separate, explicit act on the relationship**: drop the edge and
  cascade-revoke everything the introducer granted (live project shares, memberships in
  the introducer's projects), audited per ADR-0019. The `partners` row remains for
  audit/attribution history.
- Nomination Associate → Partner (FR63) is unchanged.

### 3. Agent shares attach to projects, and lapse with them

`engagement_shares` becomes **`project_shares`** (`project_id`, `agent_id`, `subject`) —
the same mirror-the-ACL mechanism (ADR-0047 §5), re-anchored. Sharing happens on the
project surface, per member row (the ADR-0060 card pattern moves there).

- While the project is active, the share is a real `agent_acls` grant.
- **Closing/completing the project automatically cascade-revokes exactly its
  `project_shares` ACL rows in one transaction** (the FR77 mechanism, kept — re-anchored).
  Re-engagement is a new project with fresh grants; that friction is deliberate.
- Project *membership* is not removed at completion — the record of who helped is
  history, and membership without shares grants nothing new. This closes leak (3) by
  construction: access = shares, and shares die with the project.

### 4. The assignment container dissolves

Retired outright (remove, don't deprecate): `project_engagements`, `engagement_shares`,
`scope_type='engagement'`, the `engagement.associate` role, the `engagement:create` /
`engagement:revoke` slugs, the `engagement.created` / `membership.graduated` /
`engagement.concluded` events, and the `/assignments` UI. A 2-party project covers the
use case — this is the parties-dial work (Phase 5 C7) meeting it from the other side.

CRUD is ported before the old page dies (standing rule): rolodex card CRUD +
bring-on-board land on **Network**; share controls land on **project detail**; a
**“My Associates”** view (per associate: live shares, projects, remove action) replaces
the per-assignment associate lists.

### 5. The Associate gets a face

An Associate logs in with the member session token (ADR-0048) and sees: the projects
they're on, the agents currently shared with them, and who introduced them. This was
previously unbuilt; it is **required scope for C7**, not a follow-up.

## FR mapping (what each requirement now means)

| FR | Was | Is |
|---|---|---|
| FR5 invite Associates scoped to engagements | per-engagement graduation | scoping = project membership + project shares |
| FR6 curated contractor network | edges to existing members | contact cards + annotations |
| FR7 access limited to introducer's shares | `engagement_shares` | `project_shares` |
| FR8 contractor profile | profile on a `partners` row | the card itself |
| FR58 reduced onboarding | invite activation (ADR-0069) | unchanged |
| FR63 nominate Associate → Partner | — | unchanged |
| FR64 graduate Contractor → Associate | per-engagement tier flip + auto-fallback | one-time bring-on-board |
| FR72 invitations | mints identity | *is* bring-on-board |
| FR77 revoke when engagement concludes | cascade on conclude + auto-demote | automatic share-lapse at project close; relationship removal separate and explicit |
| FR78 contractor↔Partner communication | required a `partners` row | outbound contact via the card; in-platform messaging begins at Associate |

## Consequences

- **The mismatch disappears** — no Partner is ever offered as a "contractor".
- **"Graduate" means one thing again** — the ADR-0074 deepening ladder. The membership
  verb is "bring on board."
- **One container fewer** (ADR-0073's direction): engagement-level / thread / assignment
  collapses to two meanings, and the third noun "Assignment" retires with ADR-0060.
- **Schema migration** (goose, additive + drops — never the baseline): contractor cards
  (rework `contractor_profiles` to stand alone), `project_shares`, retire the four
  engagement objects above. Sam/noor-style contractor edges to existing Partners are
  dropped, not migrated — they are unrepresentable in the new model.
- **ADR-0049 unchanged and cleaner** — the introducer is the billing principal via the
  durable edge; no more ambiguity while an edge ping-pongs between tiers.
- **Tutorial 32 + `tests/e2e/32-contractor-network.sh` are rewritten** with the
  implementation (first-class deliverable); tutorial 46 (deepening ladder) is untouched.
- **The web `/assignments` page, nav item, and 301 redirect** are removed once the
  replacement surfaces exist.

## Open threads

1. **Removed-associate identity** — when a removal leaves a member with no remaining
   edges, is the member token revoked immediately or left to expire? (Lean: revoke.)
2. **FR78 channel** — which outbound channel(s) a contractor card's "contact" action
   uses (mailto now; Partner integrations per ADR-0070 later).
3. **Share defaults at project creation** — whether creating a 2-party project with an
   Associate prompts agent shares inline (probably yes; UX call at build time).

## References

- PRD Journeys 4 (Alex) & 5 (Dev); FR5–8, FR58, FR63, FR64, FR72, FR77, FR78
- ADR-0045, ADR-0047, ADR-0048, ADR-0049, ADR-0060, ADR-0069, ADR-0073, ADR-0074
