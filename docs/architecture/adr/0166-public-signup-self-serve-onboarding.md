# ADR-0166: Public signup — self-serve onboarding, gated by human approval on both lanes

**Status:** Proposed — sketch for discussion, not yet accepted
**Implementation:** Not started
**Date:** 2026-07-05
**Amends:** ADR-0112 (declarative tenant provisioning) — adds a second, narrower runtime
tenant-creation path alongside the manifest path; the manifest remains the operator route
for known/managed tenants.
**Relates:** ADR-0120 (membership on-ramp — the three existing lanes), ADR-0121 (real
Keycloak login at activation — the mechanism this reuses), ADR-0104 (realm-per-collective,
host→issuer resolution), ADR-0099 (visibility standing-by-absence), ADR-0068 (Keycloak
self-registration off)

## Context

Issue #315 (milestone v0.12) names the gap plainly: there is no public signup. Every
existing on-ramp (ADR-0120) is initiated by someone already inside the system —

| Lane | Who initiates | Edge? |
|---|---|---|
| Contractor | a Partner (rolodex card) | — |
| Associate | a Partner brings a card on board | yes, introducer edge |
| Partner | a collective **admin** invite | no edge |

— and Keycloak self-registration is off everywhere (`registrationAllowed:false`, ADR-0068),
by design. 0.5 was deliberately invite-only; #315 exists to track the decision rather than
leave it implicit.

Two distinct capabilities hide under "public signup," and they were kept conflated in
#315's framing ("a new partner cannot create an account and join"):

1. **Join an existing collective** — a visitor lands on a collective's own host
   (`acme.collective.app`) and asks to become a Partner there.
2. **Create a brand-new collective** — a visitor with no existing tenant wants to found
   one from scratch.

They have different blast radii. (1) reuses infrastructure that already exists — ADR-0104's
host resolution already knows which collective a request belongs to, and ADR-0121's
`collective-provisioner` service account already knows how to mint a real Keycloak login
without opening self-registration. (2) has **no existing runtime path at all** — ADR-0112
made tenant creation a declarative, SSM-manifest, operator-converged act specifically to
keep it out of runtime request handling. A public "spin up your own collective" flow would
be the first-ever anonymous-triggered realm + DNS + TLS-cert creation, which is a materially
different trust boundary than anything the platform does today.

This ADR treats both, structured as two lanes under one shared shape: **request → human
approval → provision**. Neither lane auto-provisions on an anonymous request.

## Decision

**Both lanes are pending-request models, not create-on-submit.** A signup request is
recorded, a human approves or rejects it, and only approval triggers provisioning. This
keeps the trust model that already holds for every existing lane (Contractor via card,
Associate via Partner-vouch, Partner via admin-invite) — the platform never lets an
unvetted anonymous submission alone produce a live identity or a live tenant.

### Lane A — join an existing collective

1. **`POST /v1/public/signup`** (anonymous, host-resolved via ADR-0104's `resolveCollective`
   — the collective is implicit from `r.Host`, never a caller-supplied id). Body: email,
   display name, a short "why" freeform field. Creates a `signup_requests` row
   (`collective_id`, email, status `pending`, no token minted yet) and sends a
   confirmation email to the requester (address ownership, not identity — see Open
   Questions on verification-before-vs-after-approval).
2. **The collective's admin console** (`/admin`, alongside the existing pending-invites
   table from ADR-0120) gets a **pending signups** tab: approve / reject per request.
3. **Approve** mints an invitation exactly like `POST /v1/admin/invitations` does today
   (ADR-0120 §2) — `tier='partner'`, `workspace_id=NULL`, `card_id=NULL` — except the
   inviter is attributed as "self-serve, approved by {admin}" and the email is pre-filled
   from the request (skipping the admin having to type it in). From here it is the
   **existing accept flow verbatim**: ADR-0121's Keycloak-user-then-registry-accept
   sequence, workspace + template provisioning identical to a direct Partner invite.
4. **Reject** marks the request `rejected`; the requester is not told why (avoid giving
   spammers a signal), just that the collective isn't accepting this request.
5. **No new identity model, no new visibility rule.** Because approval routes through the
   *existing* Partner-invite machinery, ADR-0099's "no edge ⇒ reads as Partner" holds
   exactly as it already does for admin-invited Partners — coherent by construction, not
   because this ADR re-derives it.

### Lane B — create a brand-new collective

1. **`POST /v1/public/collectives`** (anonymous, no host resolution possible — there is no
   collective yet). Body: proposed org name, proposed subdomain, founder email/name. Rate
   limited harder than Lane A (this is the more expensive resource). Creates a
   `collective_requests` row, status `pending`.
2. **A platform-operator queue** (new surface — there is no "operator console" today
   beyond SSM/runbooks; this ADR proposes the minimal one: a `platform.operator`-gated
   list + approve/reject, reusing the admin-gate pattern from ADR-0088 but at
   installation scope rather than collective scope).
3. **Approve triggers a new runtime provisioning path** — the thing ADR-0112 didn't
   build: Keycloak realm creation via the **admin API** (not the boot-time realm-*.json
   import), a DNS record (Route53), an on-demand Caddy/ACME cert, a `collectives` row,
   and a founding Keycloak user with `collective.admin` — then `web` re-primes its host
   map (the same restart-to-reprime step `provision.sh` already does per ADR-0112 §2).
   This is new code; nothing today creates a Keycloak realm at runtime.
4. **The manifest path (ADR-0112) is unchanged and remains authoritative for
   operator-managed tenants**. This ADR's runtime path is additive, for
   self-serve-originated tenants only — the two must be clearly distinguished in code
   (e.g. a `provisioned_via: manifest|selfserve` column) so a future audit or the
   `provision-verify.sh` gate (ADR-0112 §5) can tell them apart and doesn't try to
   "converge" a self-serve tenant back out of existence for not being in the manifest.
5. **Reject**: no realm, no DNS, no cert — nothing was created, so nothing to tear down.

### Shared mechanics across both lanes

- **Rate limiting + abuse controls** apply to the *request* endpoints (cheap to submit,
  gated before anything expensive happens): per-IP and per-email-domain quotas, a CAPTCHA
  on submit, and a minimum request-to-approval latency isn't needed since a human is
  already in the loop — the human gate *is* the abuse control for the expensive step.
- **Email verification** happens once, at request time (click-through), so an admin/operator
  reviewing a pending request knows the address is real before spending their attention on
  it — but verification is not itself approval.
- **Notifications**: requester gets an email on submit-confirmed, approve, and reject (no
  reason on reject, per Lane A §4). Admin/operator gets a notification on new pending
  request (reuses the existing notification routing, ADR-0122).

## Consequences

- **No lane bypasses a human.** The platform's trust posture — every existing on-ramp is
  vouched for by someone already inside — is preserved, not weakened, by adding these two
  lanes. What's new is *who* can trigger the initial request (an anonymous visitor),
  not who can grant standing (still an admin or operator).
- **Lane A is cheap** — it's a thin wrapper around the existing ADR-0120/0121 Partner-invite
  path with a pending-request front door. Lane B is not — it requires genuinely new
  runtime realm/DNS/cert provisioning that has never existed before this ADR.
- **ADR-0112's declarative manifest model is not replaced.** It stays the route for
  operator-managed tenants; this ADR is additive for self-serve-originated ones, and the
  two must remain distinguishable in the data model so verify/convergence tooling doesn't
  conflate them.
- **New operator-facing surface**: a platform-scoped approval queue for Lane B didn't exist
  before; it's the smallest new admin-console-adjacent capability this ADR requires.

## Alternatives considered

- **Auto-provision on email verification alone (no human gate), either lane.** Rejected —
  for Lane A it breaks the "no edge ⇒ full Partner visibility" assumption that today only
  ever follows an admin's own act; for Lane B it means an anonymous caller can trigger
  realm/DNS/cert creation, the most expensive and abusable surface in the platform, with
  no human between the request and the spend.
- **Treat Lane B as out of scope for this ADR, ship Lane A only.** Considered — Lane A alone
  would satisfy issue #315's literal wording ("join and become a member"). Not chosen here
  because the milestone's framing and the request were explicit that both should be
  designed together, so the amendment to ADR-0112 is stated up front rather than
  discovered later as an unreconciled collision (the exact failure mode ADR-0120 itself
  was written to close).
- **Let Lane B reuse the collective-admin gate somehow (e.g. nearest existing admin
  approves).** Rejected — there is no admin of a not-yet-existing collective; forcing it
  through an unrelated admin would manufacture a spurious authority, the same shape of
  mistake ADR-0120 called out for the introducer-edge problem.

## Open questions

1. **Verification-before-approval ordering** — should the confirmation email gate be
   required before a request even reaches the approval queue (cuts queue spam), or is
   surfacing unverified requests to the reviewer with a visible "unverified" flag enough?
2. **Subdomain collision/squatting policy for Lane B** — first-come reservation at request
   time vs. only at approval time; whether a rejected request's subdomain is released
   immediately or cooldown-held.
3. **Quota model** — is there a cap on pending Lane B requests per IP/day, and is there any
   self-serve *tier* limit (e.g. free tenants capped at N seats) that interacts with
   ADR-0049 cost attribution?
4. **Where the operator queue for Lane B lives** — a new `/operator` surface, or folded into
   an existing admin surface with an installation-scope role check? No such surface exists
   today; this is new UI, not just new API.
5. **Rejection appeals / resubmission** — can a rejected requester resubmit, and is there
   any cooldown to stop resubmit-spam.

## References

- Issue #315 (milestone v0.12/"v0.7" internal numbering); ADR-0120 (on-ramp lanes),
  ADR-0121 (real Keycloak login mechanism), ADR-0104 (`collective_resolver.go` host
  resolution), ADR-0112 (declarative tenant provisioning — the manifest path this amends),
  ADR-0099 (visibility standing-by-absence), ADR-0068 (Keycloak self-registration off),
  ADR-0088 (`collective.admin` gate — the pattern Lane B's operator gate mirrors)
