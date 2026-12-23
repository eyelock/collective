# ADR-0029: Shared Go library module (`libs/`)

**Status:** Accepted
**Implementation:** Implemented — `httpx.RespondJSON` + `env.Get` landed (collapsed across services); `svcclient` landed (web's three peer-call styles — `registryCall`/`gatewayCall` + raw `http.Get` — unified onto one injectable `svcclient.Caller`, faked in tests); `auth` landed (`libs/auth` — verified-JWT parsing extracted from gateway's `verifyJWT`, now shared by gateway + web, 66% covered); `jsonx` **deliberately deferred** — its candidate helpers (`intFromAny`/`int64FromAny`/`listFromMap`) are web-only; per rule #4 below they stay in-service until a second consumer appears (reviewed 2026-05-24: no other Go service does `any`-coercion, so extracting now would be a one-service "shared" lib)
**Date:** 2026-05-23
**Supersedes:** —
**Superseded by:** —

## Context

The backend is a `go.work` workspace of independent Go modules (ADR-0002 polyglot
monorepo, ADR-0006 separate services from day one). There is **no shared import path**, so
cross-cutting helpers have been copy-pasted as each service was built out across Phase 2 and
Wave 3:

- `respondJSON` — defined identically in `gateway/main.go:1124`, `registry/main.go:323`,
  `meter/main.go:341`, `notifier/main.go:400`.
- `getenv(key, default)` — defined identically in 6 services (gateway, web, registry, meter,
  notifier, logger).
- Request-logging middleware + `statusWriter` — `gateway` (`withRequestLogging`) and `web`
  (`withLogging`) are near-identical.
- Peer-service HTTP calls — three different styles, mostly in `web`
  (`registryCall`/`gatewayCall` + raw `http.Get`), plus `gateway`'s `registryClient`.
- Upstream-error → HTTP response — ~30 bespoke `http.Error(... "X failed (status %d)")`
  strings across `web`.

This is low-severity individually but compounds: a fix or improvement to any of these has to
be made in N places, and divergence is already visible (two logging middlewares, three HTTP
clients). The architectural review names this theme T1/T7.

## Decision

Add a **`libs/` Go module** to `go.work` (module path `github.com/eyelock/collective/libs`)
containing small, dependency-light, **named-by-concern** packages:

- `libs/httpx` — `RespondJSON`, `WriteUpstreamError`, `LoggingMiddleware`, `statusWriter`.
- `libs/env` — `Get(key, default)` and typed variants as needed.
- `libs/svcclient` — a small client for inter-service HTTP/JSON calls (used by gateway + web).
- `libs/jsonx` — map/`any` coercion helpers (`IntFromAny`, etc.) currently in web.
- `libs/auth` — verified-JWT parsing (shared by gateway and, per ADR-0031, web).

Rules that keep `libs/` from rotting into a junk drawer:
1. **No business logic and no domain types** — those belong in the domain layer (ADR-0030).
2. **No database access** — `libs/` never imports `pgx`.
3. **Packages named by concern**, never a single `common`/`util` package.
4. A helper earns a place in `libs/` only when it is genuinely shared (≥2 services) and
   stable; one-off helpers stay in-service.

## Consequences

- One place to fix each cross-cutting concern; per-service LOC drops.
- New dependency edge: every service imports `libs/` (added to each `go.mod` + `go.work`).
- `libs/` itself is highly unit-testable (pure helpers) — a small coverage gain on its own.
- Ongoing discipline required to honour the anti-junk-drawer rules; reviewers enforce them.
- Enables ADR-0030 (the domain/store extraction can rely on shared `httpx`/`svcclient` seams)
  and ADR-0031 (single verified-JWT path in `libs/auth`).

## Alternatives considered

- **Status quo (keep copy-pasting).** Rejected — this is the debt being paid down.
- **One `common` package.** Rejected — becomes a dumping ground; named packages keep
  dependencies honest and intent legible.
- **Code generation / templating of the helpers.** Overkill for a handful of functions; adds
  a build step for no real gain.
- **Vendor an external micro-framework.** Rejected — these helpers are trivial and
  project-shaped; a dependency would cost more than it saves (cf. ADR-0003).

## References

- [ADR-0002 — Polyglot monorepo](./0002-polyglot-monorepo.md)
- [ADR-0006 — Separate services from day one](./0006-separate-services-from-day-one.md)
- [ADR-0009 — HTTP/JSON inter-service](./0009-http-json-inter-service-mcp-agent-facing.md)
- [ADR-0030 — Domain logic + repository seam](./0030-domain-logic-and-repository-seam.md)
