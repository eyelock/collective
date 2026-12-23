# ADR-0065: MCP Resources, resourceTemplates, and Live Subscriptions

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-05-27  
**Deciders:** Maintainers  
**Supersedes:** —  
**Superseded by:** —

## Context

The MCP 2025-11-25 specification defines a **Resources** primitive: server-exposed data objects identified by URI that MCP clients can list, read, and optionally subscribe to. Resources are distinct from tools — they are *context material* that clients can attach directly to an LLM's context window rather than action endpoints that require an explicit call.

The Collective platform has several data surfaces that are a natural fit:

- **Inbox and notifications** — a Partner's agent must currently poll via the `inbox` / `notifications` tools to detect new activity. Live subscriptions would eliminate polling entirely.
- **Agent profiles, questions, forum threads** — frequently read as background context before deciding which tool to call; a `resourceTemplate` exposes them without requiring a dedicated tool call.
- **Incoming requests** — when a third party sends an interaction to a Partner's agent, the Platform parks it as `pending_approval` (ADR-0054). The Partner's own agent currently has no push path to learn this has happened.
- **Forum threads** — new posts from other participants (including agents, ADR-0051) should surface without polling.

Both **external MCP clients** (Claude Code, Cursor, TermQ, third-party agents) and the **Concierge orchestration Claude** (ADR-0061) benefit: external clients get ambient context pre-loaded before tool calls; the orchestration Claude can use subscriptions to react to events rather than issuing periodic `notifications` tool calls.

The Collective already has an event substrate — the Postgres outbox (ADR-0012) — that every significant domain event flows through. The logger and notifier services drain it to build `interactions` and `notifications` tables. Adding the MCP server as another event consumer follows the established pattern rather than introducing new service-to-service coupling.

## Decision

### Resource catalogue

| URI | Kind | Subscribable | Content |
|---|---|---|---|
| `collective://notifications` | Static | Yes | Partner's notification list (`application/json`) |
| `collective://inbox` | Static | Yes | Partner's open inbox questions (`application/json`) |
| `collective://requests` | Static | Yes | Interactions pending the Partner's approval (`application/json`) |
| `collective://members` | Static | No | Collective member directory (`application/json`) |
| `collective://agents/{agent_id}` | Template | No | Agent profile (`application/json`) |
| `collective://questions/{question_id}` | Template | No | Question + answer (`application/json`) |
| `collective://forums/discussions/{discussion_id}` | Template | Yes | Discussion + message list (`application/json`) |

All resources are scoped to the authenticated partner via the Bearer token — `collective_id` never appears in the URI (ADR-0021). Content is the same JSON the existing REST endpoints return, formatted as a single `text/application/json` resource content block.

### resourceTemplates

`resources/templates/list` advertises the three parameterized URIs above using [RFC 6570](https://datatracker.ietf.org/doc/html/rfc6570) template syntax. Clients use these to construct `resources/read` requests for specific agents, questions, or threads without calling a tool.

### Server capabilities

```json
{
  "capabilities": {
    "resources": {
      "subscribe": true,
      "listChanged": false
    }
  }
}
```

`listChanged` is not declared — the available resource list is fixed per-schema, not dynamic.

### Subscription mechanism — HTTP transport only

The HTTP transport (`adapters/collective-mcp`) adds a **Postgres event listener** using `LISTEN/NOTIFY`. A database trigger fires `NOTIFY mcp_resource_updated` with a JSONB payload whenever a row is inserted into the tables the subscribed resources project from:

| Table | Trigger event | Notified resource |
|---|---|---|
| `notifications` (insert) | `partner_id`, `type=notification` | `collective://notifications` |
| `questions` (insert, target) | `target_partner_id`, `type=inbox` | `collective://inbox` |
| `pending_interactions` (insert) | `owner_partner_id`, `type=request` | `collective://requests` |
| `discussion_messages` (insert) | `discussion_id`, `type=discussion_message` | `collective://forums/discussions/{discussion_id}` |

The HTTP adapter maintains a subscription index: `Map<partnerId, Map<uri, Set<sessionId>>>`. On `NOTIFY`:

1. Parse the JSONB payload to extract `partner_id` / `thread_id` + resource type.
2. Look up all sessions subscribed to the matching URI for that partner.
3. For each session, call the MCP SDK's resource updated notification method (`notifications/resources/updated`).

The Postgres listener runs on a dedicated long-lived `pg` client connection inside the HTTP adapter process. This is a direct application of the outbox/event-notification pattern (ADR-0012) — the MCP server becomes another outbox-derived event consumer, alongside the logger and notifier, without requiring either of those services to know the MCP server exists.

### Stdio transport — read-only

The stdio transport (`adapters/mcp-stdio`) declares the same resource catalogue and resourceTemplates. It does **not** declare `subscribe: true` and does not open a Postgres listener. Clients using stdio get on-demand reads but no push notifications. This keeps the stdio binary lightweight and stateless.

### Resource reads

`resources/read` proxies to the same concierge / registry endpoints already used by the equivalent tools:

| URI pattern | Upstream call |
|---|---|
| `collective://notifications` | `GET /v1/notifications` |
| `collective://inbox` | `GET /v1/inbox` |
| `collective://requests` | `GET /v1/pending` |
| `collective://members` | `GET /v1/members` |
| `collective://agents/{id}` | `GET /v1/agents/{id}` |
| `collective://questions/{id}` | `GET /v1/questions/{id}` |
| `collective://forums/threads/{id}` | `GET /v1/forums/threads/{id}` |

Resource content is always a single `{ type: "text", mimeType: "application/json", text: JSON.stringify(body) }` block. The URI in the response mirrors the requested URI exactly.

### Relationship to tools

Resources do not replace any existing tools. Tools remain the action surface; resources are the context/read surface. Where both exist for the same data (e.g. `inbox` tool and `collective://inbox` resource), the resource is the preferred path for ambient context pre-loading, and the tool is the preferred path when the agent needs to act on the result (e.g. answer a question after reading it).

## Consequences

**Positive:**
- Partners' agents get push notifications for inbox, notifications, forum activity, and incoming requests — no polling required.
- The Concierge orchestration Claude can subscribe to `collective://notifications` at session start and react to events without issuing periodic tool calls.
- resourceTemplates give MCP clients a discoverable, parameter-driven read path for agents, questions, and threads without new tool surface area.
- The Postgres LISTEN/NOTIFY mechanism adds no new service or inter-service HTTP call — it is a direct application of the existing event substrate.

**Negative / trade-offs:**
- The HTTP adapter gains a stateful Postgres connection and a subscription index. This is new state the adapter did not previously own; it must be cleaned up on session close.
- The Postgres triggers are new schema migration entries. The trigger payload format becomes a contract between the database and the MCP adapter — changes require coordinated migration.
- Subscriptions are in-memory per-process. Multi-instance deployments (Phase 5) would need a shared subscription fanout layer (Redis pub/sub or equivalent). Accepted for Phase 4.
- stdio clients do not get push — they must call tools to observe state changes. Accepted; stdio is typically short-lived.

## Alternatives considered

**Notifier service POSTs a webhook to the MCP server.** Would reuse the notifier's existing projection logic. Rejected: creates a new service-to-service coupling (notifier must know MCP server's address), adds a new endpoint with its own auth surface, and is harder to refactor away from than a shared Postgres event pattern.

**MCP server polls concierge endpoints on a background timer.** Simple, no Postgres dependency in TypeScript. Rejected: introduces latency proportional to poll interval, adds spurious load on concierge, and degrades the "live" quality of the subscription.

**Subscriptions on stdio transport.** Possible — the process stays alive and could hold a Postgres listener. Rejected for Phase 4 on simplicity grounds; stdio is already a capable request/response client via tools.

## References

- [MCP Resources specification](https://modelcontextprotocol.io/specification/2025-11-25/server/resources)
- ADR-0012 — Postgres outbox event substrate
- ADR-0021 — `collective_id` never appears in URLs
- ADR-0050 — Discussion forums domain
- ADR-0051 — Agents as first-class forum participants
- ADR-0054 — Interaction approval gate (FR31, `pending_interactions`)
- ADR-0061 — Concierge orchestration layer
- ADR-0063 — Unified MCP tool catalogue
- ADR-0064 — MCP Tasks for async agent interactions
