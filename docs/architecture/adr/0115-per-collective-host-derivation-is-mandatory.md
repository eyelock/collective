# ADR-0115 — Per-collective host derivation is mandatory on user-facing surfaces

**Status:** Accepted
**Date:** 2026-06-20
**Amends:** ADR-0104 (multi-realm, one shared stack, host→issuer routing)
**Relates:** the recurring host-leak fixes — invite link (#216), inbound webhook URL (#274), and the `/about` page (this change)

---

## Context

The installation runs one shared stack serving N collectives, each on its own host
(`<slug>.<INSTALLATION_DOMAIN>`) with its own realm issuer (ADR-0104). Services are
configured with **scalar** public-URL/issuer values — `WEB_PUBLIC_URL`,
`GATEWAY_PUBLIC_URL`, `OIDC_ISSUER_URL`, `REGISTRY_PUBLIC_URL` — all of which
`render-config.sh` sets to the **primary** collective's host (c0). These scalars are correct
for infrastructure (the gateway advertises one issuer it verifies many against; service mesh
addressing) but **wrong for anything rendered to a user in a specific collective**: a c1
admin must see c1 hosts, not c0.

This bug has recurred three times, each a different surface reading a scalar where a
per-collective value was needed:

- **#216** — invite links showed the c0 host → fixed with `publicBaseFor(r)`.
- **#274** — inbound webhook URL showed the c0 host → fixed with `gatewayBaseFor(r)`.
- **`/about`** — Web / Gateway / Identity-provider showed c0 on c1, and the registry's
  `marketplace.json` / `bundle_url` carried c0 for c1-owned agents.

Each fix was a one-off. Nothing prevented the next one, so it kept reappearing. The root cause is not any single handler; it's that the
scalar fields are reachable and look right in dev (where everything is one host).

## Decision

**Per-collective host/issuer derivation is mandatory on every user-facing surface, via
named accessors. The scalar fields are PRIMARY-only fallbacks, and a guard enforces it.**

Sanctioned accessors:

| Service | Scalar (primary-only) | Use instead |
|---|---|---|
| web | `s.publicBaseURL` | `s.publicBaseFor(r)` |
| web | `s.gatewayPublicURL` | `s.gatewayBaseFor(r)` |
| web | `s.issuer` | `s.issuerFor(r)` |
| registry | `s.publicBaseURL` | `collectivePublicBase(s.publicBaseURL, slug)` |

- **web** is host-routed: `resolveCollective` stamps the per-collective `*collectiveOIDC`
  (Issuer + PublicBaseURL) into each request; the helpers read it and fall back to the
  scalar only in dev (no host-mapped collectives). `auth_oidc.go` does the same inline for
  the live OIDC flow (scalar default → per-request override) and is the reference pattern.
- **registry** is a shared service reached by `?collective_id`; it derives the per-collective
  host by swapping the first DNS label of `REGISTRY_PUBLIC_URL` with the collective slug
  (`<slug>.<INSTALLATION_DOMAIN>`), preserving scheme + port. Dev hosts without a subdomain
  are returned unchanged.

**The guard:** `services/web/host_leak_test.go` parses the package AST and fails CI if any
selector access to `publicBaseURL` / `gatewayPublicURL` / `issuer` appears outside the
allowlist (`collective_resolver.go`, `auth_oidc.go`). The next handler that reaches for a
scalar fails the build with a message naming the right helper. The registry helper is pure
and unit-tested (`publication_logic_test.go`).

## Explicitly NOT changed

- The gateway's own `GATEWAY_PUBLIC_URL` / `COLLECTIVE_ISSUER` **advertisement** stays a
  single primary value — ADR-0104: one advertised issuer, many verified;
  `provision-verify.sh` check #1 (the public-issuer invariant). Inbound events route by
  `?collective_id`, not host, so the host is cosmetic there.
- `concierge` / `collective-mcp` service-to-service URL selection (ADR-0113) — already
  correct (internal mesh URLs in-mesh).
- `/about` Registry/Concierge values remain the internal mesh addresses of shared
  single-instance services (not per-collective; admin-only display).

## Surfaces (verify code matches intent)

- web: `handlers_about.go` (Web/Gateway/Identity) → helpers; `collective_resolver.go`
  (`publicBaseFor`/`gatewayBaseFor`/`issuerFor` + dev fallback); `auth_oidc.go` (reference).
- registry: `agent_publications.go` (`marketplace.json` owner.url ×2, `bundle_url`, bundle,
  entries) → `collectivePublicBase`; `publication_logic.go` (helper).
- guard: `services/web/host_leak_test.go`; registry: `publication_logic_test.go`.

## Consequences

- One rule, one guard. A fourth instance can't merge silently — it fails CI at the source.
- New per-collective surfaces must thread the slug (registry) or use the request (web). The
  cost is a one-line accessor call; the benefit is the class of bug is closed, not chased.
