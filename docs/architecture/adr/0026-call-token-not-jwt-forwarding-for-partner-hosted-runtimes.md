# ADR-0026: Call-token, not JWT forwarding, for Partner-hosted runtimes

**Status:** Accepted
**Implementation:** Implemented — call-token primitive in `libs/auth` (ADR-0032), gateway dispatch fork + `agents.runtime_url` + `services/mock-runtime` (ADR-0038).
**Date:** 2026-05-23
**Supersedes:** —
**Superseded by:** —

## Context

Phase 3 introduces Partner-hosted agent runtimes — agents that execute on the Partner's own infrastructure, reached via HTTP from a Collective gateway. Two auth options:

1. **JWT forwarding** — pass the caller's Keycloak JWT through to the Partner runtime. Simple. The Partner sees real user identity. Same approach the gateway uses internally.
2. **Per-call call-token** — gateway mints a short-lived signed token per invocation. Partner verifies signature against the gateway's published JWKS. No user JWT leaves the platform.

This ADR captures the choice between the two auth models.

## Decision

**Per-call call-token, signed by the calling collective's JWKS. The caller's Keycloak JWT is never forwarded to a Partner runtime.**

Call-token format:
- JWT signed with the calling collective's key (existing JWKS infrastructure)
- 60s default lifetime (agent-configurable up to 5m)
- `iss` = calling collective URL, `aud` = Partner runtime URL, `sub` = `request_id`
- Claims carry `collective_id`, `caller_partner_id`, `caller_username`, `agent_id`, `engagement_level`

## Consequences

### Positive

- **Caller didn't consent to delegation.** The Partner is the agent host, not a delegate acting on the caller's identity. Forwarding the user's JWT implies the Partner can act *as* the user against anything that JWT permits — including the gateway itself. We reject that posture.
- **Per-call scope.** A leaked call-token can be used for ≤ 60s against ≤ 1 specific endpoint. A leaked user JWT can be used against the gateway directly until it expires.
- **Multi-collective Partner runtimes are trivial.** A Partner runtime trusts whichever collective's JWKS signed the inbound call-token. No per-collective onboarding, no shared secrets, no rotated credentials.
- **No per-Partner Auth integration.** Partners don't need to integrate with our Keycloak realm; they verify signatures the same way they'd verify any third-party-signed token.

### Negative

- **More gateway work.** The gateway must mint + sign a token per outbound call. Cheap (HMAC or ECDSA per call) but non-zero.
- **JWKS publishing required.** The gateway must expose `/v1/.well-known/jwks.json` (we already do for inbound verification, just need to confirm it's a Partner-reachable URL).
- **Partner can't make follow-on calls back to the gateway as the user.** This is intentional — see the consent argument above — but it does mean a Partner who wants to e.g. notify the caller of long-running progress must use the gateway's notification API, not pretend to be them.

### Neutral

- **Token shape is otherwise a normal JWT.** Standard libraries verify it. Nothing exotic to learn.

## Alternatives considered

### JWT forwarding (rejected)

Pass the caller's Keycloak JWT through. Simpler — no minting, no JWKS publishing for outbound. But:
- Caller never consented to the Partner acting as them
- A compromised Partner runtime has user-level access to the gateway (audit chaos, ACL escalation)
- Long token TTL (typically hours) gives a leaked token much more attack surface

The simplicity isn't worth the security posture cost.

### Per-Partner static credentials (rejected)

Hand each Partner a long-lived API key the gateway includes on outbound calls. Easiest to implement. But:
- Static credentials rot poorly (rotation requires per-Partner coordination)
- A leaked key compromises *all* future calls from that gateway to that Partner, not just one
- Tells us nothing about the caller — the Partner has to trust whatever the gateway says about identity, no cryptographic backing

Signature-based per-call tokens give us the same per-call cost with much better properties.

### mTLS (rejected for Phase 3, possibly Phase 4+)

The gateway presents a TLS client certificate; the Partner runtime validates against a known CA. Good security. But:
- Heavy infrastructure (cert provisioning, rotation, CA management)
- Doesn't carry per-call identity — we'd still need a token *inside* the TLS session for `caller.*`
- Adds a layer Partners might not want to operate

Out of scope for Phase 3. Could be added later as a defence-in-depth layer (call-token *over* mTLS).

## References

- [ADR-0010 — OIDC + JWT + Keycloak](./0010-oidc-jwt-keycloak.md) — the inbound auth this contrasts with
- [ADR-0014 — Multi-collective tenant isolation in code](./0014-multi-collective-tenant-isolation-in-code.md) — why `caller.collective_id` is in every call-token
- PRD FR9 (authentication), FR10 (authorisation), FR12 (auditability)
