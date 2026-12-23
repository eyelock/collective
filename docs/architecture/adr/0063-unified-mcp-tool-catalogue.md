# ADR-0063: Unified MCP Tool Catalogue

**Status:** Accepted  
**Implementation:** Implemented — shared `adapters/mcp-tools` (`@collective/mcp-tools`) catalogue; stdio (`adapters/mcp-stdio`) + HTTP (`adapters/collective-mcp`) transports wrap it  
**Date:** 2026-05-27  
**Deciders:** Maintainers  
**Supersedes:** ADR-0009 (HTTP/JSON inter-service + MCP agent-facing surface), ADR-0154 (collective-mcp adapter, formerly ADR-0062)  
**Superseded by:** —

## Context

ADR-0154 (formerly ADR-0062) introduced `adapters/collective-mcp/` — a Streamable HTTP MCP server. In parallel, `adapters/termq/` (Go, stdio) already existed as the original MCP server from ADR-0009. Both served the same purpose: expose Collective platform capabilities to MCP-aware clients.

This left two problems:

1. **Duplicated tool logic.** The Go stdio adapter (`adapters/termq/`) and the TypeScript HTTP adapter (`adapters/collective-mcp/`) defined the same tools independently. Any change to a tool required two edits in two languages.

2. **Naming confusion.** `adapters/termq/` was named after the TermQ client app it was originally built for, making it misleading — the MCP server itself has nothing to do with TermQ specifically. ADR-0154 introduced `adapters/collective-mcp/` with different tool names (`discover_agents`, `probe_agents`, `broker_to_agent`) that drifted from the original canonical names.

The key constraint from the outset was: **one tool catalogue, maintained once, served by multiple transports.** That constraint was not met.

## Decision

**Consolidate to a shared TypeScript tool catalogue** (`adapters/mcp-tools`) consumed by two separate transport binaries. Delete the Go stdio adapter entirely.

### Package structure

| Package | Role |
|---|---|
| `adapters/mcp-tools` | Shared tool catalogue. Exports `registerTools(server, token, conciergeUrl, meterUrl)`. The only place tool definitions, schema, and HTTP routing live. Tested independently with `InMemoryTransport`. |
| `adapters/collective-mcp` | HTTP/SSE transport. Validates inbound JWT, manages sessions, delegates all tool logic to `@collective/mcp-tools`. Port 7201. |
| `adapters/mcp-stdio` | Stdio transport. Loads token from disk/env, delegates all tool logic to `@collective/mcp-tools`. Spawned as a child process by MCP clients. |

### Why two transport binaries rather than one?

The token acquisition model is incompatible:
- The **HTTP adapter** receives a fresh Bearer token on every inbound request — token validation is the *entry point*.
- The **stdio adapter** loads a token from disk (`~/.collective/token`) or env once at startup — there is no inbound request layer.

Merging them into one binary would require both auth paths in a single process, plus HTTP server dependencies (`jose`, `node:http`) in what is otherwise a static stdio binary. The clean separation is: shared tool logic, separate transport wiring.

### Canonical tool names (12 total)

All names revert to short canonical form (ADR-0009 era), dropping the `_agents`/`_to_agent` suffixes introduced in ADR-0154:

| Tool | Upstream |
|---|---|
| `discover` | `GET /v1/discover?q=…` → concierge |
| `list_members` | `GET /v1/members` → concierge |
| `get_agent` | `GET /v1/agents/:id` → concierge |
| `probe` | `POST /v1/probe` → concierge |
| `interact` | `POST /v1/broker` (engagement=assistant) → concierge |
| `ask` | `POST /v1/broker` (engagement=question) → concierge |
| `usage` | `GET /v1/usage` → meter (direct) |
| `inbox` | `GET /v1/inbox` → concierge |
| `read_question` | `GET /v1/questions/:id` → concierge |
| `answer` | `POST /v1/questions/:id/answer` → concierge |
| `notifications` | `GET /v1/notifications` → concierge |
| `mark_seen` | `POST /v1/notifications/:id/seen` (or mark-all) → concierge |

All tools except `usage` route through the concierge, which enforces JWT validation, RBAC, and collective scoping (ADR-0031). `usage` hits the meter directly because it reads aggregates, not live interactions.

### Concierge addition: `GET /v1/agents/:id` proxy

The `get_agent` tool required adding `GET /v1/agents/:id` to the concierge service so the tool layer does not need to know the registry URL directly. Pattern matches all other concierge proxy endpoints.

### System prompt update

`CONCIERGE_SYSTEM_PROMPT` in `services/concierge/src/chat.ts` updated to reference the canonical tool names (`discover`, `probe`, `interact`) instead of the ADR-0154 names.

### Go adapter deletion

`adapters/termq/` (Go stdio adapter, ~600 lines) is deleted. It had no external dependents — TermQ and Claude Code both discover the server via configuration, not hard-coded language expectations. The TypeScript stdio adapter is a drop-in replacement on the same stdio + JSON-RPC 2.0 wire protocol with the same tool names.

## Consequences

**Positive:**
- Adding, changing, or testing a tool requires one edit in one place (`adapters/mcp-tools/src/tools.ts`).
- Both transports are always in sync — there is no drift.
- The Go codebase shrinks by one module; `go.work` has one fewer entry.
- Test surface is clear: `mcp-tools` owns the 20 tool tests; transport binaries own transport-layer concerns only.

**Negative / trade-offs:**
- The Go stdio adapter's integration test (`adapters/termq/integration_test.go`, which built the binary and tested it as a subprocess) has no direct TypeScript equivalent yet. The `mcp-tools` unit tests cover tool logic; a future integration test for the stdio binary would use a similar subprocess approach.
- `adapters/mcp-stdio` has no vitest-runnable tests because the server does not start from module import (stdio blocks). Transport correctness is covered by the shared tool tests + manual tutorial 5.

## References

- ADR-0009 — original MCP for agent-facing surface
- ADR-0061 — Concierge orchestration layer
- ADR-0154 (formerly ADR-0062) — collective-mcp HTTP adapter (superseded by this ADR)
- ADR-0034 — Concierge stays Postgres-free
- ADR-0031 — Trust hardening: JWT forwarding, collective_id scoping
