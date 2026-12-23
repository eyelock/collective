# ADR-0069: FR72 reshape — lighter invites + invitee self-named activation

**Status:** Accepted — **superseded in part by ADR-0120** (the card-less `tier='contractor'` invite shape is retired; the self-named activation contract below is retained, now covering the Partner lane too).
**Implementation:** Implemented — migration `20260529030000_invite_self_naming` (nullable `invitee_username`); `/public?invite=` activation flow in `services/web`.
**Date:** 2026-05-29
**Supersedes:** —
**Superseded by:** ADR-0120 (in part — the contractor invite shape)
**Amends:** ADR-0045 (collective-issued member session tokens — the accept contract changes)

## Context

FR72 invitations (ADR-0045) originally required the inviting Partner to **name the
invitee** at invite time: the `invitations` row carried `invitee_username` /
`invitee_display_name`, and accepting the magic link was a one-click confirm that
minted a partner row under that pre-chosen name.

Two problems surfaced while building the FR71 public showcase:

1. **The Partner rarely knows the invitee's preferred handle.** Pre-naming forces an
   awkward guess, and collisions only surface at accept time anyway.
2. **The public page (FR71) is the natural landing spot.** We want an invited person
   to *see what they're joining* (the showcase) and then activate — rather than land
   on a bare `/join` confirm page. The activation is also the right moment to collect
   the person's own username.

(We explicitly rejected an *open* public sign-up — entry stays Partner-mediated. See
ADR-0068. This ADR only reshapes how a Partner-issued invite is redeemed.)

## Decision

### The invite is lighter — tier + scope only

`handleCreateInvitation` no longer accepts `username` / `display_name`.
`validateInviteRequest(tier, engagementID)` validates only the tier and (for
associates) the engagement scope. `invitations.invitee_username` becomes **nullable**
and is left NULL at creation (migration `20260529030000`).

### The invitee names themselves at activation

`POST /v1/invitations/accept` (anonymous, the token is the credential) now takes
`username` + `display_name` in the body. The registry validates the username
(`validateInviteeUsername`: lowercase letters, digits, `_`, `-`; non-empty;
≤ 64 chars) **before** any DB work, mints the partner row with the supplied name,
and enforces the existing collision check at accept time (409 if taken). The gateway
forwards the two new fields to the registry and otherwise mints the member session
token exactly as before (ADR-0045).

### The invite link lands on the public showcase

Invite links now point at `/public?invite=<token>` instead of `/join?token=<token>`.
The web showcase, when `?invite=` is present, renders an **"Accept & activate"** panel
(username + display name) alongside the capability cards, posting to
`POST /public/activate`. That handler calls the gateway accept, sets the web session,
and logs the new member in (landing on `/profile?notice=welcome`). Old `/join?token=`
links 301-redirect to `/public?invite=` for back-compat.

### Error feedback is PRG-based

`/public/activate` redirects back to `/public?invite=<token>&err=<code>` on failure
(`username`, `taken`, `invalid`, `unreachable`), and the showcase renders the matching
message in the activation panel — so a refresh never re-submits.

## Consequences

- A Partner issues an invite without guessing a handle; the invitee owns their name.
- Invited people see the collective's capabilities before committing — the public
  page does double duty as showcase and activation surface.
- The accept contract gained two fields; `invitee_username`/`invitee_display_name` on
  the invitation row are now vestigial (NULL) — a later migration may drop them.
- Username collisions are still caught at accept time (the only place they can be).
- Scope: applies uniformly to Contractor and Associate invites. Sandbox "try an agent
  before activating" remains **out of scope** (would need an ephemeral preview
  credential + scoped permissions + a billing decision — its own ADR if demanded).
