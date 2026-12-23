# ADR-0113 — In-mesh MCP adapters address peers by internal URL

**Status:** Accepted  
**Date:** 2026-06-20  
**Amends:** ADR-0155 (the "MCP adapters prefer `*_PUBLIC_URL`" clause of the service-addressing convention, formerly ADR-0071)  
**Relates:** ADR-0154 (collective-mcp adapter, formerly ADR-0062), ADR-0063 (unified MCP tool catalogue), ADR-0104 (multi-realm OIDC — the previous collective-mcp blind spot, #239)

---

## Context

ADR-0155 split each addressable service into three roles — bind `*_PORT`, internal
peer `*_URL`, and externally-advertised `*_PUBLIC_URL` — and, in "Closing the
CONCIERGE / METER gap", decided that **MCP adapters prefer `*_PUBLIC_URL`,
falling back to `*_URL`**. Both MCP adapters (`mcp-stdio` and `collective-mcp`)
were given that same preference.

That conflated two deployments that look alike (both are "MCP adapters that call
concierge/meter") but address peers from opposite sides of the network boundary:

- **`mcp-stdio`** is spawned as a child process on the **partner's machine** by
  Claude Code / Cursor / TermQ. It is genuinely *outside* the service mesh and
  can only reach concierge/meter over the public ingress. `*_PUBLIC_URL`-first is
  correct for it.
- **`collective-mcp`** is a long-running HTTP service that runs **inside** the
  mesh. Only the MCP *client* reaches it via public ingress; `collective-mcp`'s
  own calls to concierge/meter are **server-to-server, on the docker network**.
  For those calls `*_PUBLIC_URL` is wrong.

In production `render-config.sh` derives `CONCIERGE_PUBLIC_URL` /
`METER_PUBLIC_URL` from the **primary public host** (`https://c0.collectives.…`).
On that host Caddy routes `/v1/*` to the **gateway**, not the concierge
(`c0-routes.conf`). The gateway has no concierge BFF routes (`/v1/discover`,
`/v1/probe`, `/v1/broker` …), so it answers with Go's `http.ServeMux` default:
the plain-text body `404 page not found`.

The symptom was a red herring. `JSON.parse("404 page not found\n")` reads `404`
as a number, then throws `Unexpected non-whitespace character after JSON at
position 4` — which read like a serialization bug in the registry. The real fault
was that an in-mesh service was making mesh calls out through the public edge to
the wrong service. Tools with a coincidental gateway equivalent (`/v1/members`,
`/v1/inbox`) "worked" by accident while silently bypassing concierge logic (e.g.
discover's ADR-0095 template filtering and demand signals); the concierge-only
tools hard-failed. Same surface, same class of blind spot as #239.

---

## Decision

### 1. In-mesh adapters address peers by internal `*_URL`

`collective-mcp` resolves its concierge/meter fetch base **internal-first**:
`CONCIERGE_URL ?? CONCIERGE_PUBLIC_URL ?? http://localhost:7200` (and likewise
for meter). The resolution lives in one tested helper, `resolveServiceUrls`. The
`*_PUBLIC_URL` rung is retained only as a defensive fallback — an in-mesh service
has no legitimate reason to reach a peer via the public edge.

This narrows ADR-0155's "MCP adapters prefer `*_PUBLIC_URL`" to **out-of-mesh
adapters only**. `mcp-stdio` keeps `*_PUBLIC_URL`-first, now documented as
deliberately the opposite of `collective-mcp` so the two are not "unified" later.

`*_PUBLIC_URL` continues to govern only what *leaves* the system — the MCP
server's own advertised `baseUrl`, OIDC resource metadata, the gateway issuer
claim. Those are untouched.

### 2. A misrouted call fails with its real cause, not a JSON SyntaxError

Every concierge/meter read in the tool/resource catalogue now goes through a
shared `readJson` helper. Before parsing, it checks the response content-type; a
non-JSON body (the plain-text mux 404, an HTML error page) is rejected with an
error naming the HTTP status, the content-type, and a snippet of the body. A
structured upstream error (a concierge 4xx with an `application/json` body)
passes straight through unchanged — handlers already branch on those.

This turns the entire "an upstream returned non-JSON" class from a cryptic
`SyntaxError` at a misleading character offset into an actionable message, so a
future misroute is diagnosed in seconds rather than mistaken for a parser bug.

---

## Consequences

- `collective-mcp`'s concierge-only tools (`discover`, `probe`, `broker`,
  brokerage `interact`/`ask`) work in the standard in-mesh deployment, and the
  tools that *appeared* to work now route through concierge — regaining ADR-0095
  template filtering and demand-signal emission instead of hitting the gateway.
- The fix is in the code default and comments, so a deployment picks it up with a
  **rebuilt and redeployed** image; a `*_PUBLIC_URL` left in env is ignored when
  `*_URL` is set.
- `readJson` slightly changes failure output for genuinely-broken upstreams only;
  all valid JSON responses (including structured non-2xx errors) are unaffected.
- **Out of scope:** running `collective-mcp` *outside* the mesh (a partner-hosted
  MCP runtime — the original ADR-0155 motivation) would need a real public route
  to the concierge, which does not exist today (the public host sends `/v1/*` to
  the gateway). Exposing the concierge via Caddy + a gateway proxy is a separate,
  larger item; this ADR covers the in-mesh deployment that actually ships.

---

## Alternatives considered

- **Set `CONCIERGE_PUBLIC_URL` to the internal URL on the box.** Treats the
  symptom by corrupting the meaning of `*_PUBLIC_URL` (the advertised address)
  and would have to be re-applied on every box; the addressing role, not the
  value, was wrong. Rejected.
- **Add a concierge public route through Caddy + the gateway.** Real work, and
  only needed for an out-of-mesh `collective-mcp` that is not a current
  deployment. Deferred to its own issue (see Consequences).
- **Drop `*_PUBLIC_URL` from `collective-mcp` entirely** (use `CONCIERGE_URL`
  only, like every other in-mesh peer). Cleaner, but keeping the fallback rung
  preserves ADR-0155's zero-config-dev property and is harmless under
  internal-first ordering.
