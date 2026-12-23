# ADR-0009: HTTP/JSON inter-service, MCP for the agent-facing surface

## Status

Accepted — 2026-05-19. Superseded **in part** by [ADR-0063](./0063-unified-mcp-tool-catalogue.md) — the MCP agent-facing surface is now the unified tool catalogue; HTTP/JSON inter-service stands.

## Context

Collective has two distinct integration surfaces:

- **Inter-service**: the gateway calls the registry, the concierge calls the gateway, the meter exposes /v1/usage, etc. These are platform-internal calls with strong shared assumptions (collective_id from JWT, well-known field names).
- **Agent-facing**: the clients (TermQ, future MCP-aware tools) talk to the platform. These are AI/agent clients that already speak Model Context Protocol — a JSON-RPC stdio dialect with tools, resources, and prompts as first-class concepts.

For each, we need a protocol that fits the consumer and minimises adapter code.

## Decision

- **Inter-service: HTTP/JSON** with conventional REST-ish routes. Predictable, debuggable with curl, no codegen required.
- **Agent-facing: MCP** (JSON-RPC over stdio) via dedicated adapters under `adapters/<client>/`. The platform itself remains HTTP/JSON; the adapter translates.

The TermQ adapter (`adapters/termq/`) is the reference shape — it speaks MCP to TermQ on one side, HTTP/JSON to the platform on the other. Future adapters for Slack, Email, web (htmx) follow the same pattern.

## Consequences

**Positive:**
- The platform's core surface is one protocol (HTTP/JSON) — easy to test, easy to log, easy to debug.
- Agent clients get a native MCP experience without the platform learning MCP.
- New client integrations land as new adapters, not core changes.

**Negative:**
- Two protocols to maintain (adapters + platform).
- MCP semantics (tool catalogues, resource subscriptions) don't map 1:1 to HTTP; some impedance mismatch in adapters.

## Alternatives considered

- **MCP everywhere.** Forces inter-service calls through JSON-RPC framing; loses the readability of `curl http://localhost:7100/...`; introduces stdio/network duality.
- **HTTP everywhere.** Agent clients lose their native protocol; every MCP-aware tool has to learn our REST surface.
- **gRPC inter-service + MCP agent-facing.** Strong typing benefit; adds codegen dependency; not justified at Phase 1 scale.

## References

- [`adapters/termq/`](../../../adapters/termq/) — reference adapter
- [`tutorial/termq-adapter.md`](../../feature-reference/termq-adapter.md)
- [MCP specification](https://spec.modelcontextprotocol.io/)
