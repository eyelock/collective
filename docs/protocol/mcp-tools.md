<!-- audience: user -->
# MCP Tools Reference

The Collective exposes its platform capabilities as an MCP tool catalogue. The same twelve tools (plus the resource catalogue) are served by two transport binaries that share the `@collective/mcp-tools` package:

| Adapter | Transport | Port | Token source |
|---|---|---|---|
| `adapters/collective-mcp` | Streamable HTTP + SSE | 7201 | Inbound `Authorization: Bearer` header |
| `adapters/mcp-stdio` | stdio (JSON-RPC 2.0) | — | `COLLECTIVE_TOKEN` env or `~/.collective/token` |

The tool logic (HTTP routing, schema, response shaping) lives once in [`adapters/mcp-tools/src/tools.ts`](https://github.com/eyelock/collective/blob/main/adapters/mcp-tools/src/tools.ts) (+ `tools_brokerage.ts` for the async task tools and `resources.ts` for resources). Every `tools/call` translates to an HTTP call against the concierge (or meter for `usage`).

## Protocol shape

JSON-RPC 2.0. For stdio: one message per line. For HTTP: Streamable HTTP per the MCP spec.

| Method | Direction | Purpose |
|---|---|---|
| `initialize` | client → server | handshake — returns `protocolVersion`, `serverInfo`, `capabilities` |
| `notifications/initialized` | client → server | post-handshake notification; no response |
| `tools/list` | client → server | returns the array of tool definitions below |
| `tools/call` | client → server | invokes a tool by name with `{ name, arguments }` |
| `tasks/get` / `tasks/result` / `tasks/cancel` / `tasks/list` | client → server | the async task API driving `interact` + `ask` (ADR-0064) |
| `resources/list` / `resources/read` | client → server | the resource catalogue below |
| `resources/subscribe` | client → server | push `resources/updated` notifications (HTTP adapter; ADR-0065) |

Prompts and sampling are **not** supported.

All errors come back as JSON-RPC `error` objects (code, message). Tool-level "no" responses (denials, missing fields) flow back as text content inside a normal `tools/call` result so a calling agent can branch on them.

## Async task mode (ADR-0064)

`interact` and `ask` are registered as MCP **task tools**: the call returns immediately with a task handle (`taskId`, `status: "submitted"`); a background coroutine drives the upstream HTTP call; the client polls `tasks/get` until a terminal state (`completed` / `failed` / `cancelled`), then fetches the result via `tasks/result`. Tasks live in an in-memory store with a **15-minute TTL**. An approval-gated interaction (FR31) completes the *task* with `status: "pending_approval"` in the payload — the calling agent decides whether to re-poll the interaction or surface the approval to the user. See the [async-tasks tutorial](../feature-reference/async-tasks.md).

## Pagination

List-shaped tools (`discover`, `list_members`, `notifications`, `usage`) take optional `cursor` + `limit` (1–100, default 50) arguments and return `nextCursor` when more rows exist. Cursors are opaque (base64 offsets).

## Tools

### `discover`

Search the registry through the concierge.

```json
{ "name": "discover", "arguments": { "q": "joke", "cursor": "…", "limit": 50 } }
```

All arguments optional. Returns the concierge `/v1/concierge/discover` body (plus `nextCursor`) wrapped under MCP content.

### `list_members`

List Partners in the collective (username + partner_id). Arguments: `cursor?`, `limit?`.

### `get_agent`

Fetch one agent by ID.

```json
{ "name": "get_agent", "arguments": { "agent_id": "<uuid>" } }
```

### `probe`

Ask the Concierge to capability-probe every (or selected) agent in parallel and return them ranked by confidence.

```json
{
  "name": "probe",
  "arguments": {
    "query": "anything CSS-related?",
    "agent_ids": ["<uuid>", …]       // optional — probe only these
  }
}
```

Recommended pattern: `probe` first, pick the top candidate, then `interact`.

### `interact` (task tool)

Broker a call to a registered agent via the gateway. **Async**: returns a task handle; poll `tasks/get`.

```json
{
  "name": "interact",
  "arguments": {
    "agent_id": "<uuid>",                 // required
    "engagement_level": "assistant",      // optional: probe | assistant | question | consultancy
    "payload": { … }                      // optional, agent-specific
  }
}
```

A 403 denial from the gateway flows through as structured data inside the task result (not as an MCP error).

### `ask` (task tool)

Submit a question to a Partner via their agent. The agent is NOT invoked; the target Partner answers later. **Async**: returns a task handle.

```json
{ "name": "ask", "arguments": { "agent_id": "<uuid>", "question": "Got time to debug a CSS issue?" } }
```

The task result carries the gateway's submission response, including the `question_id` the asker can poll on later.

### `usage`

Query the meter's usage aggregates. Routes to the meter directly (not the concierge).

```json
{
  "name": "usage",
  "arguments": {
    "partner": "<uuid>", "agent": "<uuid>",
    "since": "YYYY-MM-DD", "status": "ok",
    "cursor": "…", "limit": 50
  }
}
```

All filters optional and combinable. Returns the meter `/v1/usage` body.

### `inbox`

List open questions targeting the authenticated Partner.

```json
{ "name": "inbox", "arguments": {} }
```

### `read_question`

Fetch one question (with its answer if answered).

```json
{ "name": "read_question", "arguments": { "question_id": "<uuid>" } }
```

Visible to the asker and the target Partner only; anyone else gets a structured 404 (silent denial — NFR10).

### `answer`

Reply to a question. Only the target Partner is permitted.

```json
{ "name": "answer", "arguments": { "question_id": "<uuid>", "answer": "Sure — paste the CSS." } }
```

A second attempt to answer the same question returns 409.

### `notifications`

List the authenticated Partner's notifications. Arguments: `include_seen?` (default false), `cursor?`, `limit?`.

### `mark_seen`

Mark one notification as seen. Omit `notification_id` to mark all unseen at once.

```json
{ "name": "mark_seen", "arguments": { "notification_id": "<uuid>" } }
```

## Resources (ADR-0065)

Static, subscribable resources:

| URI | Backed by | Updates push on |
|---|---|---|
| `collective://notifications` | `GET /v1/notifications` | new notification |
| `collective://inbox` | `GET /v1/inbox` | new question |
| `collective://requests` | `GET /v1/interactions` | new pending approval (ADR-0054) |
| `collective://members` | `GET /v1/members` | — |

Resource templates:

| URI template | Backed by |
|---|---|
| `collective://agents/{agent_id}` | `GET /v1/agents/{agent_id}` |
| `collective://questions/{question_id}` | `GET /v1/questions/{question_id}` |
| `collective://forums/discussions/{discussion_id}` | `GET /v1/discussions/{discussion_id}` (push on new message) |

Subscriptions are served by the **HTTP adapter**: a dedicated Postgres `LISTEN mcp_resource_updated` connection fans `resources/updated` notifications out to the affected sessions (partner-scoped resources only reach that Partner's sessions). The stdio adapter advertises basic `resources` capability without `listChanged` push.

## Response envelope

Every `tools/call` result is wrapped:

```json
{ "content": [ { "type": "text", "text": "<pretty-printed upstream JSON>" } ] }
```

## Authentication

**stdio adapter**: reads a Bearer token from `COLLECTIVE_TOKEN` env (overrides) or `${COLLECTIVE_CONFIG_DIR:-~/.collective}/token` (the file `collective login` writes); exits if neither is present. No JWT refresh — when the token expires, re-run `collective login` or set a fresh `COLLECTIVE_TOKEN`.

**HTTP adapter**: receives a Bearer token on every inbound request, validated against Keycloak's JWKS, then forwarded upstream to the concierge. Session identity is per-request. It also serves OAuth discovery metadata for MCP clients (`GET /.well-known/oauth-authorization-server`, `GET /.well-known/oauth-protected-resource`) alongside the MCP endpoint (`POST /mcp`, `GET /mcp` for the SSE stream, `DELETE /mcp` for session teardown) and `GET /health`.

## Adding a new tool

1. Add the tool definition to `registerTools` in [`adapters/mcp-tools/src/tools.ts`](https://github.com/eyelock/collective/blob/main/adapters/mcp-tools/src/tools.ts) (task-style tools live in `tools_brokerage.ts`).
2. Add a test case to `adapters/mcp-tools/src/tools.test.ts` (update the tool-count assertion too).
3. Document here.

Both transports pick it up automatically — no changes needed in the transport binaries.
