# ADR-0061 — Concierge Orchestration Layer

**Date:** 2026-05-26  
**Status:** Accepted  
**Implementation:** Implemented — `services/concierge` `POST /v1/chat` Claude tool-use loop (discover/probe/broker/ask/list_members tools)  
**Supersedes:** none  
**Supplements:** ADR-0058 (Persistent Concierge Web Integration)

---

## Context

ADR-0058 ships the persistent Concierge drawer as a "mask" — a seeded agent (`…0004`) the web brokers to via a single `POST /v1/broker` call with the full conversation history folded into a flat prompt string. That staging post was recorded as binding:

> "The progressive target — recorded here as binding — is an orchestration surface (a conversational concierge-service endpoint that runs discover → triage → broker and reports gaps honestly, delivering FR18–22 properly). When that lands, the web element repoints from `/v1/broker {concierge-agent}` to that endpoint; the drawer UX is unaffected."

The mask approach has structural limits that compound as the collective grows: every turn pays a full catalog fetch regardless of the question; it cannot chain queries (discover then detail one agent); it cannot list members; it cannot actually dispatch to an agent within a session.

ADR-0009 already decided that MCP is the agent-facing surface and TypeScript was chosen for the concierge (ADR-0011) specifically because it gives first-class access to the Anthropic SDK for tool-use. The infrastructure for this decision has been in place since Phase 1.

## Decision

Add `POST /v1/chat` to the concierge service. The endpoint drives a Claude tool-use loop over the concierge's own existing HTTP endpoints (`/v1/discover`, `/v1/probe`, `/v1/broker`, `/v1/members`). The web drawer repoints from `POST /v1/broker {concierge-agent}` to `POST /v1/chat`.

The seeded concierge agent (`…0004`) is kept on the platform for TermQ/CLI callers that still speak `POST /v1/broker`. Withdrawal via FR74 is deferred to a cleanup PR.

### Tools exposed to Claude inside `/v1/chat`

| Tool | Calls | When to use |
|---|---|---|
| `discover` | `GET /v1/discover?q=` | First call when partner asks what the collective can do |
| `list_members` | `GET /v1/members` | When partner asks who's here or who's available |
| `probe` | `POST /v1/probe` | After discover returns candidates — confirm capability before brokering |
| `broker` | `POST /v1/broker` | After probe confirms — dispatch to the agent |
| `ask` | `POST /v1/broker` (engagement_level=question) | Submit an async question to a partner via their agent |

### `/v1/members` proxy

The registry already has `GET /v1/members` (any authenticated collective member can list peers). The concierge adds a thin proxy so the `list_members` tool handler does not need to know the registry URL directly, matching the pattern of all other concierge endpoints.

### Web handler branching

`handleConciergeAsk` now branches on `ConciergeTarget`:

- **Empty target (front door):** serialize the session thread into a messages array and call `POST /v1/chat`. Claude handles discovery, probing, and brokerage as needed.
- **Explicit target (Discover → "Ask this agent"):** keep the existing single-shot `POST /v1/broker` path. The drawer's "Ask this agent" flow is not affected.

### Response shape

`POST /v1/chat` returns `{ "result": { "reply": "..." } }` — the same shape the broker returns — so `parseConciergeReply` in the web handler requires no changes.

### Keyless fallback

When `ANTHROPIC_API_KEY` is absent, `/v1/chat` returns a structured message explaining the situation rather than an error. The web drawer renders it as a normal concierge reply.

## Consequences

**Positive:**
- FR18–22 (discover → probe → triage → broker) are now reachable from the web front door.
- Context is passed as a proper messages array; Claude maintains conversational state natively.
- Each tool call is lazy — only the data actually needed for the question is fetched.
- RBAC, JWT forwarding, and demand-signal emission all remain in the existing endpoint handlers.
- The concierge stays Postgres-free (ADR-0034): every tool call goes through existing HTTP services.

**Negative / risks:**
- `/v1/chat` incurs Anthropic API costs on every front-door turn. Keyless instances degrade gracefully rather than billing unexpectedly.
- The tool loop introduces latency: a discover → probe → broker chain is three round-trips before a reply. This is acceptable for the conversational front-door UX.
- Iteration cap (10 tool calls per turn) prevents unbounded loops but could truncate a very complex orchestration. The cap can be tuned if production data shows it binding.

## References

- [ADR-0009](./0009-http-json-inter-service-mcp-agent-facing.md) — MCP is the agent-facing surface
- [ADR-0011](./0011-go-backend-typescript-concierge.md) — TypeScript/Anthropic SDK for the concierge
- [ADR-0034](./0034-demand-signals-for-concierge-gap-awareness.md) — Concierge stays Postgres-free
- [ADR-0058](./0058-persistent-concierge-web-integration.md) — The mask; §Consequences names this ADR as binding
- [docs/protocol/mcp-tools.md](../../protocol/mcp-tools.md) — Canonical tool descriptions (reference shape)
