# ADR-0154: Collective MCP Adapter

**Status:** Superseded  
**Implementation:** N/A — absorbed into the unified tool catalogue; `adapters/collective-mcp` survives as the HTTP transport wrapping `@collective/mcp-tools` (ADR-0063)  
**Date:** 2026-05-26  
**Deciders:** Maintainers  
**Supersedes:** —  
**Superseded by:** ADR-0063
**Formerly numbered:** ADR-0062 — renumbered 2026-07-04 (ADR-cleanup #434) to resolve a collision with ADR-0062 (collective plugin model — skills / per-workspace encryption), the pervasively-referenced ADR that keeps the number.

## Context

ADR-0061 introduced `POST /v1/chat` on the concierge service, which drives a Claude tool-use loop to orchestrate discover→probe→broker. The initial implementation hand-rolled five tool definitions (`discover`, `list_members`, `probe`, `broker`, `ask`) in `chat.ts` and executed them by calling the concierge's own HTTP endpoints via a `selfBase` URL (the self-call pattern).

This approach works but has two drawbacks:

1. **Coupling** — the tool shape and execution logic live inside the orchestrator; adding or changing a tool requires editing `chat.ts`.
2. **Not composable** — a hand-rolled HTTP shim can't be shared with other MCP-capable clients (CLI, future agents, external tools).

The Model Context Protocol (MCP) provides a standard interface for tool servers. The Anthropic SDK's `messages.create` already accepts `tools:` in Anthropic format, and any MCP client can translate between the two. Exposing Collective data points as a proper MCP server decouples the tool surface from the orchestration logic and makes it available to any MCP client.

## Decision

**Add `adapters/collective-mcp/` — a standalone HTTP MCP server on port 7201** that exposes Collective data points as MCP tools over the Streamable HTTP transport (`@modelcontextprotocol/sdk` v1.29.0).

**Update `services/concierge/src/chat.ts`** to use an injectable `McpClientFactory` instead of the hand-rolled `executeChatTool`. In production, the factory creates a `StreamableHTTPClientTransport` client connected to `http://localhost:7201`, forwarding the partner's Bearer token in the `Authorization` header.

### MCP server design

- **Transport**: `StreamableHTTPServerTransport` (Streamable HTTP, stateful sessions with `randomUUID()` as session ID generator).
- **Auth**: Bearer JWT validated via jose against the existing Keycloak realm (`collective-platform` audience). Same pattern as `services/concierge/src/index.ts`. The raw token is closed over in tool handlers so each tool call is RBAC-scoped to the issuing partner without re-validating per call.
- **OAuth discovery**: `GET /.well-known/oauth-authorization-server` returns metadata pointing to the Keycloak realm, enabling MCP clients to discover the authorization server without hard-coding URLs.
- **Endpoint**: `POST /mcp`, `GET /mcp`, `DELETE /mcp` (standard Streamable HTTP). `GET /health` for liveness probes.
- **No database**: All reads forward to registry (`:7101`); all writes forward to gateway (`:7100`). No new schema.

### Tools exposed

| Tool | Upstream endpoint |
|---|---|
| `discover_agents` | `GET /v1/agents?q=…` → registry |
| `list_members` | `GET /v1/members` → registry |
| `get_agent` | `GET /v1/agents/:id` → registry |
| `probe_agents` | `POST /v1/probe` → gateway |
| `broker_to_agent` | `POST /v1/interact` (engagement=assistant) → gateway |
| `ask_agent` | `POST /v1/interact` (engagement=question) → gateway |

### Concierge integration

`runChatLoop` accepts a `McpClientFactory` parameter:
- Connects the MCP client per-request (so the partner's JWT is always current).
- Calls `client.listTools()` to get the Anthropic-compatible tool list.
- Passes it to `anthropic.messages.create({ tools: … })`.
- When Claude returns `tool_use`, calls `client.callTool(...)` and returns the `text` content blocks as a string for the `tool_result`.
- If the MCP server is unavailable, logs a warning and runs without tools (graceful degradation).
- Closes the client after each loop via `client.close()`.

### System prompt update

The Concierge system prompt is updated to reference the new MCP tool names (`discover_agents`, `probe_agents`, `broker_to_agent`, `ask_agent`, `list_members`) instead of the old short names.

## Consequences

**Positive:**
- Tool definitions are authoritative in one place (`adapters/collective-mcp/src/tools.ts`), not duplicated.
- Any MCP-capable client (future CLI verb, external agent harness) can connect to `:7201` and use the same tools with its own JWT.
- `runChatLoop` is easier to test: inject a fake `McpClientFactory` returning a mock `Client` without stubbing `fetch`.
- `COLLECTIVE_MCP_URL` env var lets operators point the concierge at a remote MCP instance in staging/production.

**Negative / trade-offs:**
- An extra service to run in `make dev` (port 7201 added to `mprocs.yaml`).
- Per-request MCP client construction adds ~1 TCP connection per `/v1/chat` call; acceptable for local dev and low-traffic production.
- Streamable HTTP session management (in-memory `sessions` map) is not horizontally scalable without a shared session store; this is Phase 4 scope.

## References

- ADR-0061 — Concierge orchestration layer (`POST /v1/chat`)
- ADR-0034 — Concierge stays Postgres-free
- ADR-0031 — Trust hardening: JWT forwarding, collective_id scoping
- [MCP Streamable HTTP specification](https://spec.modelcontextprotocol.io/specification/basic/transports/#streamable-http)
