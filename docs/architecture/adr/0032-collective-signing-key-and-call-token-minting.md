# ADR-0032: Collective signing key + call-token minting

**Status:** Accepted
**Implementation:** Implemented — `libs/auth` call-token primitive (`Signer.Mint` / `VerifyCallToken` / `PublicJWKS`) + gateway publishes its JWKS landed; both consumers landed since — inbound dispatch (`services/notifier/inbound.go::routeInbound`, ADR-0038/0071) and Partner-runtime invoke (`services/gateway/runtime.go`).
**Date:** 2026-05-24
**Supersedes:** —
**Superseded by:** —

## Context

ADR-0026 specified the **call-token** format (a short-lived JWT signed by the calling collective, used to assert a caller identity for a single outbound/service-to-service call) but was design-only, deferred to Phase 3. ADR-0028 left the inbound-dispatch mechanism deferred with a **recommendation** (Option B + a per-call *signed* call-token, converging on ADR-0026). ADR-0031 item 1 authenticated partner traffic end-to-end but explicitly deferred **item 3** (service/background calls — e.g. notifier inbound dispatch) waiting on exactly this signing infrastructure.

So three threads converge on one missing piece: **the collective has no signing key and no way to mint/verify call-tokens.** Keycloak signs *partner* JWTs; nothing signs *collective* assertions. This is the keystone of Phase 3 — it unblocks Partner-hosted runtimes (FR62, NFR9) *and* closes the v0.2.0 inbound-dispatch caveat.

## Decision

1. **The gateway is the sole holder of the collective's signing private key and the sole minter of call-tokens.** Other services (registry, meter, notifier, external Partner runtimes) only ever *verify*, against the published public key. This keeps the private key's blast radius to one service.
2. **RS256**, reusing the existing `jwx` + JWKS machinery already in `libs/auth` for Keycloak verification. The call-token is a normal JWT — standard libraries verify it.
3. **The collective publishes its public key at `GET /v1/.well-known/jwks.json`** on the gateway — unauthenticated and Partner-reachable, so any verifier (a Partner runtime; or registry/meter for internal hops) checks signatures locally with no IdP round-trip.
4. **`libs/auth` gains a call-token path** (`Signer` + `VerifyCallToken`) distinct from the Keycloak partner-JWT path. Call-tokens are a **second issuer** (`iss` = collective URL), verified against the collective JWKS — never confused with partner JWTs (`iss` = Keycloak).
5. **Token shape per ADR-0026:** `iss` = collective, `aud` = target (Partner runtime URL, or an internal endpoint), `sub` = request_id; private claims carry `collective_id`, `caller_partner_id`, `caller_username`, `agent_id`, `engagement_level`. TTL 60s default, **capped at 5m**.
6. **Key custody in practice:** dev generates an ephemeral key at startup (`GenerateSigner`); production loads a stable key from a secret (`COLLECTIVE_SIGNING_KEY_PEM` / secret manager) so the published JWKS survives restarts. **Rotation:** publish the new key in the JWKS alongside the old `kid`, mint with the new key; retire the old `kid` after one max-TTL window (≤5m) — no token outlives its key in the set.

## Consequences

- **One signing surface.** The private key lives only in the gateway; a compromise elsewhere can't mint tokens. Verification is free and decentralised (JWKS).
- **Closes ADR-0028 / ADR-0031 item 3** for inbound dispatch (the gateway can now assert the email-sender's identity on an internal hop) and **enables ADR-0026** Partner-hosted runtimes (the gateway mints a call-token the Partner verifies).
- **New public endpoint** (`/v1/.well-known/jwks.json`) that must remain Partner-reachable in deployed environments.
- **Operational:** key provisioning + rotation become a deployment concern (acceptable; standard JWKS practice).
- A leaked call-token is usable for ≤5m against ≤1 audience — far weaker than a leaked partner JWT.

## Alternatives considered

- **Shared collective key across services** (any service mints). Rejected — spreads the private key across notifier/gateway/etc., widening the blast radius for no real gain; the gateway is already the trust hub.
- **Keycloak token-exchange / impersonation** (ADR-0028 Option C). Rejected — heavy per-call IdP round-trip + per-realm config.
- **Static shared service secret** (ADR-0028 bare-secret). Rejected — "anything with the secret can act as anyone," no per-call scope, the posture ADR-0028's recommendation explicitly moved past.

## References

- [ADR-0026 — Call-token, not JWT forwarding, for Partner-hosted runtimes](./0026-call-token-not-jwt-forwarding-for-partner-hosted-runtimes.md) — token format this implements
- [ADR-0028 — Service-to-service trust for inbound channel routing](./0028-service-to-service-trust-for-inbound-channels.md) — this resolves it (Option B + signed token)
- [ADR-0029 — Shared Go library module](./0029-shared-go-library-module.md) — `libs/auth`
- [ADR-0031 — Service trust boundary & auth model](./0031-service-trust-boundary-and-auth-model.md) — item 3 unblocked by this
- PRD FR62 (external compute), NFR9 (mutual trust), NFR24 (hot-swap providers)
