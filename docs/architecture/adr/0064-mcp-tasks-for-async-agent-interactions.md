# ADR-0064: MCP Tasks for Async Agent Interactions

**Status:** Accepted. Superseded **in part** by [ADR-0195](./0195-a-cancelled-interaction-is-recorded.md) — a cancelled request is now recorded (Cancellation section); the rest stands.
**Implementation:** Implemented
**Date:** 2026-05-27  
**Deciders:** Maintainers  
**Supersedes:** —  
**Superseded by:** ADR-0195 **in part** — the Cancellation section: a cancelled request is recorded.

## Context

The MCP 2025-11-25 specification introduces a **Tasks** utility: a server-side lifecycle primitive (`tasks/create`, `tasks/update`, `tasks/get`, `tasks/list`, `tasks/cancel`) that lets a tool return a task handle immediately and resolve asynchronously. The client polls or subscribes rather than blocking on a single round-trip.

Today every Collective MCP tool is synchronous — the tool handler `await`s the upstream HTTP call and returns the result in one shot. This works for lightweight reads (`discover`, `list_members`, `notifications`) and fast canned agents. It breaks down in two places:

1. **LLM agent interactions.** `interact` and `ask` may drive a full LLM round-trip through the concierge. Cold-start latency (Keycloak token validation + Claude API call) can reach 30–60 seconds. The MCP client (Claude Code, Cursor) holds the connection open for the full duration. If the network drops or the client re-tries, the underlying LLM call is orphaned and the cost is lost.

2. **Approval-gated interactions (FR31, ADR-0054).** When `requires_approval = true`, the gateway parks the interaction as `pending_approval` and waits for the owner to act. This is inherently async — the tool call cannot resolve until a human approves or stops it. There is currently no way to express this in a synchronous MCP tool response.

Both cases have a natural fit with the Tasks primitive: fire the interaction, receive a task ID, poll until the task reaches a terminal state.

## Decision

**Introduce MCP Tasks for `interact` and `ask` (Phase 5 scope).** The two tools gain an `async: boolean` input (default `false` for backwards compatibility). When `async: true`:

1. The tool handler starts the upstream call non-blockingly and returns immediately with `{ task_id, status: "running" }` as the tool result text.
2. The MCP server registers the task via `server.server.createTask()` (SDK method, spec §tasks/create).
3. A background worker drives the upstream call; on completion it calls `server.server.updateTask(task_id, { status: "completed", result: ... })` or `status: "failed"`.
4. The MCP client calls `tasks/get` with the task ID until it sees a terminal state.

### Task states

| State | Meaning |
|---|---|
| `running` | Upstream call in flight |
| `completed` | Upstream call returned; `result` carries the agent response |
| `failed` | Upstream call errored or was cancelled |
| `pending_approval` | Gateway parked the interaction (ADR-0054); waiting for owner action |

`pending_approval` is a Collective extension state surfaced in the `result` payload — not a new MCP state. The task remains `running` from the MCP spec's perspective until the gateway resolves it.

### Task store

Phase 4 (local dev, single-process): **in-memory `Map<string, Task>`** in `adapters/mcp-tools`. Task entries expire after 15 minutes (background sweep) to bound memory.

Phase 5 (cloud/multi-instance): task state must be externalised (Redis or Postgres `mcp_tasks` table). This is explicitly out of scope here.

### Cancellation

If the MCP client sends `tasks/cancel`, the task handler calls `AbortController.abort()` on the underlying `fetch()`. The gateway detects the aborted connection and does not write an outbox event (Go `r.Context()` cancellation already propagates). The task moves to `failed` with `reason: "cancelled"`.

### Scope: only `interact` and `ask`

All other tools remain synchronous. Reads (`discover`, `list_members`, `get_agent`, `notifications`, `inbox`, `usage`) are fast enough that async adds latency (extra poll round-trip) with no benefit. `probe` fires a synchronous capability check; async would complicate the discover→probe→interact flow without benefit. `answer` and `mark_seen` are point writes with sub-100ms latency.

### Backwards compatibility

`async` defaults to `false`. Clients that omit it get synchronous behaviour unchanged. Existing concierge system prompt and chat loop are unaffected.

## Consequences

**Positive:**
- LLM agent interactions no longer block the MCP transport connection for 30–60 seconds.
- Approval-gated interactions have a clean polling path: the calling agent can poll `tasks/get` rather than re-issuing the `interact` tool call.
- Orphaned LLM calls (client drops) are detected via `AbortSignal`, saving API cost.

**Negative / trade-offs:**
- The `interact` and `ask` tool handlers become stateful — they must write to and read from the task store, which is new state the MCP layer didn't previously own.
- In-memory task store is not horizontally scalable. Accepted for Phase 4; flagged for Phase 5 externalisation (same constraint as the HTTP session map in the collective-mcp adapter).
- The discover→probe→interact flow in the concierge system prompt must be updated: when `async: true`, Claude must poll `tasks/get` after calling `interact`, which requires a new tool or a modified loop.
- MCP Tasks were introduced in the 2025-11-25 spec. SDK support (`server.server.createTask()` etc.) must be verified against `@modelcontextprotocol/sdk` version at implementation time; the API surface may differ from the spec draft.

## Alternatives considered

**Keep everything synchronous; raise the HTTP timeout.** Simple, no new state. Does not solve the approval-gate case (unbounded wait). Does not handle client reconnects. Rejected.

**Return a `question_id` / `interaction_id` immediately and let the client call `read_question` to poll.** Reuses existing endpoints. Requires the calling agent to know which poll endpoint to use — couples tool usage to platform-internal IDs. Less clean than a first-class task lifecycle. Acceptable interim workaround but not the target shape.

**Server-Sent Events for streaming progress.** The Streamable HTTP transport already supports SSE; the concierge could stream partial LLM token output. Orthogonal to Tasks — they solve different problems. SSE is a Phase 5 consideration for streaming agent responses.

## References

- [MCP Tasks specification](https://modelcontextprotocol.io/specification/2025-11-25/basic/utilities/tasks)
- ADR-0061 — Concierge orchestration layer (`POST /v1/chat`, `runChatLoop`)
- ADR-0063 — Unified MCP tool catalogue (`adapters/mcp-tools`, `registerTools`)
- ADR-0054 — Interaction approval gate (FR31 — `pending_approval` state)
- ADR-0038 — Partner-runtime dispatch + inbound call-token
