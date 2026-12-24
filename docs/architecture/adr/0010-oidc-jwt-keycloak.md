# ADR-0010: OIDC + JWT + Keycloak as identity provider

## Status

Accepted — 2026-05-19

## Context

The platform needs to authenticate users (Partners) and carry identity through the call chain (CLI/UI → concierge → gateway → registry). Options range from:

- **Roll our own**: own user table, own password hashing, own session store.
- **OIDC-shaped IdP**: standard protocols, off-the-shelf identity, multiple IdP options.
- **Hosted IdP service**: Auth0, Clerk, Cognito.

Phase 1 is local-first (ADR-0007); we need something that runs in a dev Docker container without internet access. Phase 2 web auth needs OIDC's authorization-code flow. Phase 3 multi-collective may want federation.

## Decision

**OIDC + JWT + Keycloak.**

- **Keycloak** is the IdP. Runs locally in Docker for dev, declaratively configured via `infra/keycloak/realm-collective.json`. Standard OIDC discovery; we don't depend on Keycloak-specific features beyond realm import.
- **JWT** bearer tokens for service-to-service identity propagation. Custom claims:
  - `partner_id` (the caller's Partner UUID)
  - `collective_id` (the slug of the tenant, e.g. `c0`)
  - `partner_role` (a coarse platform role, distinct from per-workspace RBAC roles)
- **Two-layer validation**: concierge validates JWTs on its `/v1/` prefix; gateway re-validates independently. Defence in depth — bypassing the concierge still hits a JWT check at the gateway (see [`tutorial/access-control.md`](../../feature-reference/access-control.md)).
- **JWKS** is fetched lazily, cached, rotated automatically (`jose.createRemoteJWKSet` in TS; `jwx.NewCache` in Go).

## Consequences

**Positive:**
- Standard protocols mean any OIDC-compatible IdP can replace Keycloak later (e.g. cloud-hosted IdP in Phase 3).
- JWT carries identity end-to-end; no per-hop session lookup.
- Custom claims (`partner_id`, `collective_id`) flow without extra DB hops.
- Web auth (OIDC redirect with PKCE, see ADR-0024) reuses the same Keycloak client.

**Negative:**
- Keycloak is heavyweight in Docker (~1 minute first-boot for realm import).
- JWT lifetimes are a tradeoff between revocation latency and re-auth friction (set to 30 minutes for dev).
- Token bloat — claims add ~1.3KB per request header.

## Alternatives considered

- **Roll our own auth.** Tempting for simplicity; immediately collides with OIDC redirect flow for web (Phase 2). Reinventing standards.
- **Auth0 / Clerk hosted IdP.** Better DX for Phase 2 production; not local-friendly for Phase 1; vendor lock-in.
- **PASETO instead of JWT.** Smaller, safer token format; smaller ecosystem; not justified given mature JWT tooling.

## References

- [`infra/keycloak/realm-c0.json`](../../../infra/keycloak/realm-c0.json) and [`realm-c1.json`](../../../infra/keycloak/realm-c1.json)
- [`services/gateway/auth.go`](../../../services/gateway/auth.go)
- [`tutorial/access-control.md`](../../feature-reference/access-control.md)
- ADR-0024 (OIDC redirect with PKCE for web)
- PRD FR1, NFR8
