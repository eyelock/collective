# ADR-0155 — Service-addressing convention (PORT / URL / PUBLIC_URL)

**Status:** Accepted  
**Implementation:** Implemented — PORT / `*_URL` / `*_PUBLIC_URL` three-role model across services (`mprocs.yaml`, `docker-compose.yml`); `GATEWAY_PUBLIC_URL` issuer alignment in the notifier; CONCIERGE + METER public-URL gap closed  
**Date:** 2026-05-30  
**Author:** Maintainers
**Formerly numbered:** ADR-0155 was authored as ADR-0071 — renumbered 2026-07-04 (ADR-cleanup #434) to resolve a collision with ADR-0071 (call-token as sole authentication for inbound dispatch), the auth-spine ADR referenced across the security-ADR cluster and gateway/notifier code, which keeps the number.

---

## Context

Every service binds a port and may be reached by peers or by external clients. As the
system grew, three distinct addressing roles emerged — but they were never explicitly named,
and two services (concierge, meter) had no way to express the internal/public split that
gateway, registry, and web already could.

The gap: `CONCIERGE_URL` and `METER_URL`
are consumed by both internal peer services (web, concierge) _and_ by external MCP adapters
(mcp-stdio, collective-mcp). In a deployment where MCP clients connect via public ingress
but peers communicate over an internal mesh, there is no variable to express the split.

---

## Decision

### The three-role convention

Every service participates in one or more of these roles. The roles only collapse to a single
`http://localhost:<port>` value in local dev.

| Role | Variable pattern | Default | Used when |
|---|---|---|---|
| **Bind port** | `<SERVICE>_PORT` | see table below | The port the service binds locally (`ListenAndServe`). |
| **Peer URL** | `<SERVICE>_URL` | `http://localhost:<port>` | What _other services_ use to reach it (service-to-service, internal mesh). Present only for services that _receive_ peer calls. |
| **Public URL** | `<SERVICE>_PUBLIC_URL` | `http://localhost:<port>` (via `<SERVICE>_URL` where applicable) | The externally-reachable base URL embedded in things that leave the system: the gateway's JWKS issuer claim, webhook callback URLs, notification deep-links, git-bundle source URLs, and MCP-adapter endpoints. Present only for services that embed their own address. |

**Rule:** every `*_URL` and `*_PUBLIC_URL` must default to `http://localhost:<the service's PORT>` so
local dev (`make dev`) is zero-config — no operator touches any of these.

### Per-service matrix

| Service | Port | `*_PORT` | `*_URL` | `*_PUBLIC_URL` | Notes |
|---|---|---|---|---|---|
| **gateway** | 7100 | `GATEWAY_PORT=7100` | _(none — gateway has no peer callers)_ | `GATEWAY_PUBLIC_URL=http://localhost:7100` | **Security-critical**: used as the `iss` claim in the collective signer (ADR-0032). Must match the JWKS URL that partner runtimes fetch. Never derive this from `GATEWAY_PORT` at runtime — always set it explicitly in non-localhost deploys. |
| **registry** | 7101 | `REGISTRY_PORT=7101` | `REGISTRY_URL=http://localhost:7101` | `REGISTRY_PUBLIC_URL=http://localhost:7101` | Public URL embedded in marketplace.json + git-bundle source URLs. |
| **meter** | 7300 | `METER_PORT=7300` | `METER_URL=http://localhost:7300` | `METER_PUBLIC_URL=http://localhost:7300` | Public URL used by MCP adapters (see gap closure below). Defaults to `METER_URL` when unset. |
| **notifier** | 7400 | `NOTIFIER_PORT=7400` | _(none — not called by peers)_ | _(none — embeds `WEB_PUBLIC_URL`, not its own)_ | Reads `GATEWAY_URL` for inbound dispatch and `WEB_PUBLIC_URL` for notification deep-links. |
| **web** | 7500 | `WEB_PORT=7500` | _(none — not called by peers directly)_ | `WEB_PUBLIC_URL=http://localhost:7500` | Embedded in notification deep-links by the notifier. |
| **concierge** | 7200 | `CONCIERGE_PORT=7200` | `CONCIERGE_URL=http://localhost:7200` | `CONCIERGE_PUBLIC_URL=http://localhost:7200` | Public URL used by MCP adapters (see gap closure below). Defaults to `CONCIERGE_URL` when unset. |
| **collective-mcp** | 7201 | `COLLECTIVE_MCP_PORT=7201` | `COLLECTIVE_MCP_URL=http://localhost:7201` | _(none)_ | Internal — concierge uses `COLLECTIVE_MCP_URL` to reach the MCP tool server. |
| **logger** | _(none)_ | — | — | — | No HTTP binding; DB-only. |
| **mock-runtime** | 7600 | `MOCK_RUNTIME_PORT=7600` | — | `MOCK_RUNTIME_PUBLIC_URL=http://localhost:7600` | Dev/test only — never deploy. |

### Gateway-issuer security constraint

`GATEWAY_PUBLIC_URL` is the value written as the `iss` (issuer) claim into every
collective-signed JWT that the gateway mints (ADR-0028/0031/0032). Partner runtimes and the
notifier verify these tokens by fetching `{iss}/v1/.well-known/jwks.json`. Therefore:

- `GATEWAY_PUBLIC_URL` **must be the URL that verifiers can reach over the network** — not the
  internal mesh address, not `localhost`, not any value that resolves differently in the
  verifier's network context.
- In production the gateway's internal bind address (`GATEWAY_PORT`) and its public issuer URL
  (`GATEWAY_PUBLIC_URL`) will differ. Setting them to the same value silently breaks partner
  runtime verification.
- The gateway must **never** fall back to deriving the issuer from `GATEWAY_PORT` alone — the
  signer panics on an obviously wrong issuer rather than serving a quietly broken JWKS.

### Closing the CONCIERGE / METER gap

Prior to this ADR, `CONCIERGE_URL` and `METER_URL` served a dual purpose:

1. Service-to-service (web → concierge, concierge → meter): internal mesh address.
2. MCP client-facing (mcp-stdio, collective-mcp → concierge/meter): external address.

These two roles are now split:
- Internal services continue to use `CONCIERGE_URL` / `METER_URL`.
- MCP adapters prefer `CONCIERGE_PUBLIC_URL` / `METER_PUBLIC_URL`, falling back to
  `CONCIERGE_URL` / `METER_URL` when unset (which in turn defaults to localhost). This
  preserves zero-config dev and backward compatibility for any operator already setting only
  the `*_URL` vars.

---

## Consequences

- **Dev stays zero-config**: all defaults resolve to `localhost:<port>`. No `.env` changes
  required for `make dev`.
- **Internal/public split is expressible**: operators can set `CONCIERGE_URL=http://internal:7200`
  and `CONCIERGE_PUBLIC_URL=https://concierge.example.com` to separate the internal mesh from
  what MCP clients are told to use.
- **Gateway-issuer constraint is documented**: non-obvious but security-critical behaviour is
  now a first-class ADR statement rather than a code comment.
- **Backward compat**: any deployment that already sets `CONCIERGE_URL` / `METER_URL` and does
  not set the `*_PUBLIC_URL` variants continues to work identically.
- **No migration required**: all changes are additive env vars with correct defaults.
