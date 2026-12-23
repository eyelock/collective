# Current Architecture (rollup)

`overview.md` is the original Phase 1 design map, frozen at the point the system was first skeletoned out. This page is the derived, living counterpart: the actual service topology and the ADR-backed decisions that are load-bearing *today*. When it drifts from the code, fix this page — it has no independent authority of its own; `services/`, `adapters/`, `libs/`, and the ADR index are the source of truth.

## Services

| Service | Lang | Port | Responsibility |
|---|---|---|---|
| `gateway` | Go | 7100 | JWT validation, ACL resolution, agent invocation, outbox writes. Single MCP permission enforcement point. |
| `registry` | Go | 7101 | Agents, ACLs, workspaces, RBAC, partners, skills/plugins, the internal marketplace, the git-backed skill store. |
| `concierge` | TypeScript | 7200 | MCP discovery + brokerage — the agent-facing client surface (Streamable HTTP + stdio via `adapters/`). |
| `meter` | Go | 7300 | Projects `interactions` → `usage_aggregates`; computes true cost per key-source (ADR-0117/0118/0119) and per-Partner distribution. |
| `notifier` | Go | 7400 | Projects `interactions` → per-Partner notifications; the SSE relay for live UI updates (ADR-0141). |
| `web` | Go (htmx + Basecoat) | 7500 | Server-rendered UI for non-technical Partners. Was Pico-styled (ADR-0023); restyled onto Basecoat components (ADR-0124). Live, not a future client. |
| `logger` | Go | — | Drains the Postgres outbox (ADR-0012) into the immutable `interactions` log. No listen port. |
| `security-scanner` | Python | 7700 | Thin HTTP wrapper around the SkillSpector CLI (ADR-0145); scans skill bodies for capability signals. Internal-only, called by the gateway's River worker over a call-token. |
| `mock-runtime` | Go | 7600 | Stand-in Partner-hosted agent runtime for E2E/local dev — verifies the gateway's call-token contract (ADR-0026/0038). Not part of the production topology. |

Auth is Keycloak (OIDC) on 8080; Postgres on 5432. `make dev` boots the whole stack under mprocs.

## Adapters (`adapters/`)

- `collective-mcp` / `mcp-stdio` / `mcp-tools` — the two MCP transports (Streamable HTTP, stdio) sharing one tool catalogue.
- `channels/` — inbound/outbound integration adapters, each owning its own protocol quirks: `slack`, `email`, `github-issues`, `github-discussions`, `jira`. See [`docs/guides/integrations.md`](../guides/integrations.md) for the ownership model and per-channel setup guides.

## Client surfaces

- `clients/cli` — the `collective` CLI (tech-team + scripting surface).
- `services/web` — the Partner-facing browser UI (server-rendered, Basecoat-styled).
- TermQ / native clients connect over `adapters/mcp-stdio`.

## Decisions currently load-bearing

This is not the full ADR index (`docs/architecture/adr/INDEX.md` has ~166 and growing) — just the ones that shape how you should read the rest of the codebase:

- **ADR-0012** — Postgres outbox as the event substrate; every side-effecting write is transactional with the outbox row.
- **ADR-0014 / 0015 / 0019** — multi-collective tenant isolation, RBAC permission slugs (not role names), ACL audit snapshots.
- **ADR-0023 → ADR-0124** — server-rendered htmx web UI, restyled from Pico onto Basecoat components; the rendering approach (htmx, no build pipeline) is unchanged, only the look.
- **ADR-0031** — every service validates JWTs independently; no "trusted internal service."
- **ADR-0117 / 0118 / 0119** — multi-vendor BYOK, true-cost ledger, and per-key-source distribution. A Partner's own LLM key (or the collective's) is resolved and billed honestly, never silently substituted.
- **ADR-0127** — agents are addressed owner-qualified (disambiguates a bare agent name across owners).
- **ADR-0133 / 0138 / 0140 / 0146 / 0147** — the Skills IDE: Bronze/Silver/Gold medallion grading, the security shield, and the internal marketplace for browsing and installing another Partner's listed skills (copy-on-install, never a live link).
- **ADR-0139** — list pagination: bare array body + RFC 8288 `Link: rel="next"` header, no `has_more` field. Some pre-ADR-0139 endpoints (e.g. `GET /v1/usage`) still carry the legacy shape — see [`docs/protocol/api.md`](../protocol/api.md)'s migration note.
- **ADR-0141** — the SSE spine: live-updating forum threads via notifier, with a polling fallback.
- **ADR-0142 / 0144** — member offboarding: soft `deactivate` (reversible, hides from discovery, preserves attributed history) vs. hard `purge` (blocked while any history exists).
- **ADR-0145 / 0161** — the security-scanner shield and fail-closed marketplace capability card (real capability derivation, never renders an unscanned skill identically to a clean one).
- **ADR-0155** — service-addressing convention: `<SERVICE>_PORT` / `<SERVICE>_URL` (peer) / `<SERVICE>_PUBLIC_URL` (externally reachable) — collapse to `localhost:<port>` in dev. `GATEWAY_PUBLIC_URL` is security-critical (it's the JWT `iss` claim).
- **ADR-0157** — HTTP `/v1` path conventions (plural collections, kebab-case, state changes are POSTs, reserved prefixes).

## Where to look next

- Contracts: [`docs/protocol/api.md`](../protocol/api.md) (HTTP), [`docs/protocol/openapi/`](../protocol/openapi/) (generated specs, gateway only today), event stream and MCP tool docs alongside it.
- Schema: [`docs/architecture/schema.md`](./schema.md).
- Decision history: [`docs/architecture/adr/INDEX.md`](./adr/INDEX.md).
- Feature-by-feature developer walkthroughs (also the E2E specs): [`docs/feature-reference/`](../feature-reference/).
