# ADR-0031: Service trust boundary and authentication model

**Status:** Accepted
**Implementation:** Implemented — **all four items done.** Item 2: web's unverified `decodeClaims` replaced with `libs/auth` signature verification. Item 1: gateway and web forward the validated `Authorization: Bearer` on internal hops; registry and meter validate it via `libs/auth`. **Item 3** (service call-token for the notifier→gateway inbound dispatch hop): the notifier mints a per-request call-token via `libs/auth.Signer` (ADR-0028 Option B); the gateway verifies it against its own JWKS before dispatching. The `INTERNAL_SERVICE_TOKEN` fallback has been removed — call-token is the sole mechanism and `COLLECTIVE_SIGNING_KEY_PEM` is required in all environments (ADR-0071). See `services/notifier/inbound.go::routeInbound` and `services/gateway/internal_dispatch.go::handleInternalDispatch`. **Item 4** (network-isolation deployment invariant) is documentation.
**Date:** 2026-05-23
**Supersedes:** —
**Superseded by:** —

## Context

Before this decision, authentication was enforced unevenly across services:

- **Gateway** — full JWKS validation of partner JWTs (`gateway/auth.go` `verifyJWT`):
  signature, issuer, audience. This is the OIDC/JWT posture of ADR-0010.
- **Web** — decoded JWT claims **without verifying the signature** (`decodeClaims`:
  base64-decode the payload and trust it), relying on the token having come from web's own
  PKCE exchange (ADR-0024).
- **Registry / meter / notifier** — did **no token validation**. They trusted
  `?collective_id=<slug>` and `?caller=<uuid>` query params, a Phase-1 dev convenience.

Two facts made the "internal services don't authenticate" posture **a choice, not a
constraint**:

1. **JWT validation is local, not an IdP round-trip.** A service verifies a token's signature
   against Keycloak's cached JWKS public keys — no per-request call to Keycloak. Any service
   can do this via a shared `libs/auth` (ADR-0029), so there is no meaningful cost barrier to
   validating at internal services.
2. **The reason registry/meter did not validate was a plumbing gap.** On a partner-initiated
   call, the gateway validated the Bearer JWT and then **stripped it, forwarding a derived
   `?caller=<uuid>`**. Registry never received a token to validate.

"Internal services" bundles **two different call types** that need different answers:

- **Partner-initiated calls** (partner → gateway → registry/meter). A real partner JWT exists
  and can be forwarded, so these *can and should* be authenticated end-to-end.
- **System / background calls** (logger draining the outbox; meter/notifier projection loops on
  a 500 ms ticker; inbound-channel dispatch). These run on a schedule and **carry no partner
  JWT**, and therefore need a *service* identity (NFR9).

Note this does **not** contradict ADR-0026. That ADR's "never forward the Keycloak JWT" rule
governs **external, Partner-hosted runtimes across a trust boundary** — you don't hand a
partner's real credential to someone else's machine. Forwarding it to *our own* internal
services inside the trust domain is a different case and is not precluded.

The architectural review names this theme T3.

## Decision

Adopt **defence in depth**, not "the gateway is the only thing that checks":

1. **Authenticate partner traffic end-to-end (this consolidation pass).** The gateway forwards
   the validated JWT (`Authorization: Bearer`) on internal hops; **registry and meter validate
   it locally via `libs/auth`** against Keycloak's JWKS. Caller identity is taken from the
   verified token, not from a `?caller=` query param — that bare-trust path is retired for
   partner-initiated calls.
2. **Web verifies signatures (this pass).** Web is partner-facing, so it MUST verify the JWT
   signature via `libs/auth` before trusting any claim. `decodeClaims` is replaced, not kept.
3. **Service identity for system/background calls.** Background callers get a signed
   service call-token converging on the ADR-0026 / ADR-0028 mechanism (one scheme, not a
   bespoke third one).
4. **Network isolation is a documented deployment invariant — a backstop, no longer the sole
   defence.** Internal services MUST NOT be publicly routable in any deployed environment.

## Consequences

- Tenant identity is verified at each partner-traffic hop, not assumed from the gateway alone;
  a misrouted or directly-reached internal call no longer bypasses auth for partner traffic.
- Web's partner-facing unverified-decode hole is closed.
- Small, uniform wiring cost: each affected service imports `libs/auth` and validates; the
  gateway forwards the header it already holds.
- `security-audit` tooling can assert the invariants: no internal service on a public
  interface; web verifies signatures; partner hops carry a forwarded token.
- A single NFR9 story: service-to-service auth lands via the call-token, not a new mechanism.

## Alternatives considered

- **Keep `?caller=` trust + rely solely on network isolation.** Rejected — this was the
  concern that prompted the ADR; an undocumented single-line-of-defence boundary is one
  refactor away from being silently broken.
- **Validate at every service *and* build a bespoke service identity now.** Partially adopted:
  partner-JWT validation and the existing
  ADR-0026/0028 call-token are used rather than a bespoke scheme invented here.
- **Status quo, undocumented.** Rejected — the posture was sound in dev but invisible and
  uneven (web's unverified decode being the sharpest edge).

## References

- [ADR-0010 — OIDC + JWT + Keycloak](./0010-oidc-jwt-keycloak.md)
- [ADR-0014 — Multi-collective tenant isolation in code](./0014-multi-collective-tenant-isolation-in-code.md)
- [ADR-0024 — OIDC authorization-code-with-PKCE for web](./0024-oidc-redirect-pkce-for-web.md)
- [ADR-0026 — Call-token, not JWT forwarding, for Partner-hosted runtimes](./0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md) — its no-forward rule is external-only; service call-token reused for item 3
- [ADR-0028 — Service-to-service trust for inbound channel routing](./0028-service-to-service-trust-for-inbound-channels.md) — the item 3 mechanism
- [ADR-0029 — Shared Go library module](./0029-shared-go-library-module.md) — `libs/auth`
- PRD NFR9 (service-to-service auth), FR9 (authentication), FR10 (authorisation), FR12 (auditability)
