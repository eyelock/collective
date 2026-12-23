# Collective Architecture Overview

Collective is the cooperative glue layer between Partners who already trust each other. It hosts the runtime services that broker access to each Partner's expertise — represented as agents — through a permission-enforcing gateway, a discovery layer (the Concierge), and an attributable event stream.

This document is the **original Phase 1 design map** — the diagram and roadmap below describe the system as first skeletoned out, and are kept as historical orientation. For the *current* service list and shipped state, see [`CURRENT.md`](./CURRENT.md). For the *why* behind specific decisions, see [`adr/`](./adr/). For the *contracts* — HTTP routes, event payloads, MCP tools, database schema — see [`schema.md`](./schema.md) and [`protocol/`](../protocol/).

## The Big Picture

```
                       ┌─────────────────────────────────────────┐
                       │  Clients & Adapters                     │
                       │                                         │
                       │  CLI    TermQ    Web (P2)   iOS (P2/3)  │
                       │   │      │        │            │        │
                       │   └──────┴────────┴────────────┘        │
                       └─────────────────┬───────────────────────┘
                                         │ HTTP/JSON, MCP
                                         ▼
                       ┌─────────────────────────────────────────┐
                       │  Concierge                              │
                       │  Discovery + brokerage. TypeScript.     │
                       └─────────────────┬───────────────────────┘
                                         │
                                         ▼
                       ┌─────────────────────────────────────────┐
                       │  MCP Permission Gateway                 │
                       │  Authn, authz, route, emit event.       │
                       │  <200ms p95. Go.                        │
                       └────┬──────────────────┬─────────┬───────┘
                            │                  │         │
                  ┌─────────┴────┐    ┌────────┴───┐  ┌──┴───────┐
                  │  Registry    │    │  Outbox    │  │  Auth    │
                  │  ACLs,       │    │ (Postgres) │  │ (Keycloak│
                  │  workspaces  │    │            │  │  OIDC)   │
                  │  Go          │    │            │  │          │
                  └──────────────┘    └─────┬──────┘  └──────────┘
                                            │
                                  ┌─────────┴─────────┐
                                  ▼                   ▼
                          ┌─────────────┐     ┌─────────────────┐
                          │  Logger     │     │  Meter          │
                          │  Interaction│     │  Resource usage │
                          │  history.   │     │  Go.            │
                          │  Go.        │     │                 │
                          └─────────────┘     └─────────────────┘
```

## Components

| Component | Responsibility | Tech | PRD |
|---|---|---|---|
| **gateway** | MCP permission gateway. Authenticates, authorises, routes, emits event. | Go | NFR1, FR33–39 |
| **registry** | Partner Workspaces, agents, per-consumer ACLs. | Go | FR10–17 |
| **concierge** | LLM-driven capability discovery + brokerage. | TypeScript | FR18–25 |
| **logger** | Drains outbox → `interactions` (immutable log). | Go | FR43 |
| **meter** | Projects `interactions` → `usage_aggregates` (per caller/agent/day/status). | Go | FR44, FR45, FR47 |
| **auth** | OIDC + tenancy claims (shim over Keycloak). | Go / Keycloak | FR1, NFR8 |
| **adapters/collective-mcp** | MCP server — Streamable HTTP transport. Used by Claude Code, web clients. | TypeScript | NFR23 |
| **adapters/mcp-stdio** | MCP server — stdio transport. Used by Claude Code local, Cursor, TermQ. | TypeScript | NFR23 |
| **adapters/mcp-tools** | Shared tool catalogue (`registerTools`). Consumed by both MCP adapters. | TypeScript | NFR23 |
| **clients/cli** | Tech-team CLI for direct platform interaction. | Go | Phase 1 UX |

## Cross-cutting Decisions

(Each gets a full ADR in [`adr/`](./adr/) as we work.)

- **Polyglot monorepo with logical separation.** Each service has its own `go.mod` or `package.json`; root `go.work` and `pnpm-workspace.yaml` tie them together.
- **External tools stay external** — YNH, TermQ, `eyelock/assistants` are dependencies, not absorbed.
- **Partner Workspace as core domain concept** — every Partner owns one; the assistants pattern is the model.
- **Workspace data lives in Collective storage**, secured platform-side (encryption at rest NFR6, per-collective isolation NFR8).
- **Separate services from day one** — operational independence per NFR15, NFR23, NFR24.
- **Local-first dev** — services run natively (Go + air, TS + tsx watch), Postgres + Keycloak in Docker, orchestrated by mprocs reading `Procfile`.
- **Cloud target deferred** until we have something worth deploying.
- **HTTP/JSON inter-service, MCP (JSON-RPC) on the gateway's agent-facing surface.**
- **Auth: OIDC + JWT, Keycloak as IdP.** Custom claims for `collective_id` (tenancy) and `partner_role`.
- **Event substrate: Postgres outbox.** Transactional with state changes. Swap for NATS/Kafka if volume demands.
- **Native-first clients with web parity.** TermQ for Phase 1; web + native macOS/iOS Phase 2; Android Phase 3.

## Phase 1 Roadmap (Local)

| Week | Goal |
|---|---|
| 1 | Skeleton: monorepo + docker-compose + Procfile + `make dev`. Two services serving `/health`. Postgres + Keycloak booting. |
| 2 | **DONE** — Auth wired: Keycloak realm `collective` boots declaratively, gateway and concierge both validate JWTs independently against the JWKS. `partner_id` extracted from custom claims. `X-Partner-ID` placeholder retired. |
| 3 | **DONE** — Registry extracted into `services/registry/` on :7101. Owns agents + agent_acls + partners tables and exposes HTTP/JSON: `GET /v1/agents` (search), `GET /v1/agents/{id}` (one), `GET /v1/agents/{id}/access?caller=…` (combined metadata + ACL decision, single hop for the gateway). Gateway no longer touches agent tables; concierge dropped its Postgres dependency entirely. Measured: gateway interact 4–8ms, registry access lookup 2–3ms — well under the 200ms NFR1 budget. |
| 4 | Loop closes. `tell-me-a-joke` (open) + `tell-me-a-secret` (Kai-only) end-to-end. Events tagged with engagement-spectrum level. Meter consumer added. PRD Phase 1 exit. |

## What's NOT in this repo

| Repo | Why external |
|---|---|
| `github.com/eyelock/ynh` | General-purpose harness assembly engine; has external users; consumed as a dependency |
| `github.com/eyelock/termq` | General-purpose native macOS terminal app; connects via `adapters/mcp-stdio` |
| `github.com/eyelock/assistants` | A reference Partner Workspace + cross-vendor plugin marketplace |
| Larkspur (Partner-built) | Local agent runtime; potential Phase 2 candidate for the downloadable-plugin distribution mode; separate ownership |

## Getting Started

```bash
make install     # install air, mprocs, pnpm deps
make dev         # boot postgres + keycloak + services
```

Then visit:
- Gateway health: http://localhost:7100/health
- Concierge health: http://localhost:7200/health
- Keycloak admin: http://localhost:8080 (admin / admin)
