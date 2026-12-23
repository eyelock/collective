# ADR-0068: Profile visibility + public collective showcase (FR69, FR71)

**Status:** Accepted
**Implementation:** Implemented — `partners.profile_visibility` (migration `20260529010000_profile_visibility`); unauthenticated showcase in `services/web/handlers_public.go`.
**Date:** 2026-05-29
**Supersedes:** —
**Superseded by:** —

## Context

Two related requirements govern who can see a Partner and what an outsider sees
of the collective:

- **FR69** — a Partner controls the visibility of their profile *independently
  from their agent access policies*: they can show or hide their existence and
  capabilities.
- **FR71** — the collective exposes a public-facing capability profile to
  **unauthenticated** users, at whatever level the collective chooses to expose.

The collective is a trust-mediated network: members are introduced through other
Partners, and most surfaces are authenticated. FR71 is the one deliberately
*public* surface. It must reveal capability without leaking the membership roster
or any non-consenting Partner.

## Decision

### Profile visibility is a three-state field on the Partner (FR69)

`partners.profile_visibility ∈ { public, collective, private }`, defaulting to
`collective`. It is orthogonal to agent ACLs — a Partner can be `private` while
still owning open agents, or `public` while their agents stay restricted.

- `GET /v1/members` filters out `private` partners **unless** the caller is that
  partner (self) or a collective admin. `public` and `collective` profiles are
  visible to authenticated members.
- `PATCH /v1/partners/{username}` updates `display_name` + `profile_visibility`.
  Allowed for the target partner (self) or a collective admin only.

### The public showcase is `GET /v1/public/collective` (FR71)

Unauthenticated (listed in `isPublicPath`, no bearer required). It returns the
collective's `name`, `public_tagline`, and a list of **agents that satisfy
*both*** of:

1. their **owner** has `profile_visibility = 'public'`, and
2. the **agent itself** has an `open` ACL (`subject='open'`, `level != 'denied'`).

Each agent carries its `owner_username` for attribution ("by kai"). The endpoint
exposes capability, never the roster: a Partner who is not `public` contributes
nothing, and a public Partner's non-open agents are excluded. Visibility (FR69)
is therefore the lever that governs FR71 exposure — there is **no separate
"enable public profile" flag**; setting profiles to `public` is sufficient.

### The web layer is a thin renderer

`web` proxies `GET /v1/public/collective` and renders a **standalone** showcase
template (no `base.html` nav/auth chrome) at `/public`. It holds no visibility
logic — it reflects what the registry returns (ADR-0037).

### Handlers sit behind a `partnerDB` seam

The FR69/FR71 registry handlers access the database through a `partnerDB`
interface (ADR-0030), so the visibility-filtering and public-listing logic is
unit-testable without a live database; the pgx implementation is the E2E-owned
seam.

## Consequences

- The public page is safe to expose: it can only ever show capability that a
  Partner has opted into (`public` + open ACL). No roster leak.
- "Set your profile to Public" is the single, obvious control — no hidden
  collective-level toggle to forget.
- FR69 and FR71 are coupled by design: visibility is the exposure lever for both
  the authenticated member list and the public showcase.
- Turning a stranger who finds the public page into a member is **out of scope
  here** — entry to the collective is Partner-mediated (FR72 invitations). A
  public "request access" flow was explicitly considered and rejected as
  contradicting the trust model.
