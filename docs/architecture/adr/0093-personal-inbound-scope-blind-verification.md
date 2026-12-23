# 0093 — Personal inbound: every instance can verify

- Status: Accepted
- Implementation: Implemented — `ListAdapterCreds` (all instances, per-row key) feeds the inbound webhook resolver; `inbound_ready` computed on the list projection; Inbound setup rows render for every inbound-capable adapter on BOTH integrations pages
- Date: 2026-06-06
- Amends: ADR-0086 (inbound resolved only collective instances), ADR-0092 (whose "only structural difference" clause this deletes)

## Context

ADR-0092 unified the Integrations tab into one shared surface but allowed one
structural difference: the Inbound setup rows appeared only on the admin page,
"because inbound exists only at collective scope today." That carve-out was rejected: the two screens must
not differ. The honest version of that requirement is not hiding the rows on one
page or showing a lying label on the other — it's making personal inbound
real.

Two findings while doing so:

- The inbound webhook handler resolved verification secrets from
  **collective-owned instances only** (`ListCollectiveAdapterCreds`). The
  dispatch pipeline after verification is already instance-agnostic — events
  route through bindings — so the scope restriction was only in the
  secret-trying loop.
- `inbound_ready` was **never computed anywhere**: the template read a field
  no backend set, so the "⚠ not receiving events yet" warning was
  unconditionally on.

## Decision

1. **Every instance can verify; what it may reach depends on whose it is**
   (amended 2026-12-21, see below). The webhook resolver tries the inbound
   secret of *every* registered instance of the adapter in the collective —
   personal and collective-owned alike (`ListAdapterCreds`, decrypting each
   row under its own key: workspace key for partner rows, collective key for
   collective rows). The delivery then acts as the instance whose secret
   verified it; if a personal and a collective-owned instance both verify,
   the collective-owned one is used.
   - A **collective-owned** instance (only an admin can create one) reaches any
     binding of its adapter in the collective, and maps any linked handle.
   - A **personal** instance reaches only bindings recorded against that same
     instance, and maps only its owner's own linked handle. Any other sender
     is stored as an external author and is not shown as a member, then or
     later (ADR-0135 §2).
   - A binding with no instance recorded is reachable only through a
     collective-owned one.
   - A verified delivery with no binding it may reach gets 200 and changes
     nothing.
   - A comment edit or delete applies only to a comment on the ticket the
     delivery resolves to, stored through the same adapter; through a personal
     instance, also through that same instance.
2. **`inbound_ready` is real.** The list projection decrypts inbound-capable
   rows just to test secret presence (`signing_secret` for Slack,
   `webhook_secret` for GitHub Issues/Discussions); a decrypt failure
   degrades to `false`, never fails the list.
3. **The UI difference dies.** The Inbound setup disclosure renders for every
   inbound-capable adapter row on both pages — same template, same status,
   same webhook URL (the endpoint is per-collective; the secret identifies
   the instance). GitHub Discussions joins the row condition — its inbound
   path existed but the row never showed it. Both pages' footnotes are now
   the identical sentence.

ADR-0092's contract tightens to: **the only allowed difference between the
two Integrations tabs is the scope wording passed in the dict.** Nothing
structural. Nothing capability-shaped.

## Consequences

- A member can wire their own Slack app end-to-end — outbound by bot token,
  inbound by their stored signing secret — without an admin-owned instance.
- More secrets tried per delivery (instances of the adapter in the
  collective, not just collective-owned ones) — small bounded loop, HMAC per
  try.
- E2E ch33 §L proves personal-secret verification live: a personal-secret-signed Slack
  `url_verification` handshake echoes the challenge; a wrong-secret signature
  is refused 401; the list projection reports `inbound_ready` truthfully.
- A cross-page web test renders both tabs from one fixture and asserts the
  inbound surface on each — structural parity is now regression-tested, not
  vigilance-dependent.

## Amendment 2026-12-21

Decision 1 first read "verification is scope-blind": any verifying secret
dispatched alike. Decision 1 above replaces it. Personal inbound stays, limited
to the integration's own bindings and its owner's own handle. JIRA verifies
like the other adapters: a delivery that no JIRA instance's secret verifies,
including when none has a secret, is refused with 401 and not archived.

**Upgrade note.**

- A JIRA integration with no webhook secret stops receiving events until one is
  set (on the Integrations tab, and on the JIRA webhook).
- A binding that relies on a personal integration's secret but records another
  instance, or none, stops receiving its deliveries. Rebind it to that
  integration, or store the secret on a collective-owned one.
- Comments stored before this change can be edited or deleted from outside only
  through a collective-owned integration.
- Messages, comments and discussions already stored with an external author, in
  a scope bound to a personal integration when the migration runs, are never
  mapped to a member. All others resolve as before.
- Rows already stored with a member as author cannot be told apart, and stay as
  they are.
