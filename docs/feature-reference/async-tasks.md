# Async Task Mode for `interact` and `ask`

**ADR:** 0064  
**E2E:** null (MCP-client-only feature)

## Why async matters

Every `interact` and `ask` call drives an upstream LLM round-trip through the concierge. Cold-start latency (Keycloak token validation + Claude API call) can reach 30–60 seconds. When the MCP client holds the connection open for the full duration, a dropped network link orphans the in-flight call and wastes the API spend.

Two scenarios make synchronous behaviour structurally wrong:

1. **Long-running LLM agents.** The client times out before the agent finishes.
2. **Approval-gated interactions (ADR-0054).** The gateway parks the interaction as `pending_approval` until the workspace owner acts — an inherently unbounded wait.

Async task mode solves both: fire the interaction, receive a task handle, poll until done.

## How it works

Both `interact` and `ask` are registered as MCP task tools via the SDK's experimental task API (`server.experimental.tasks.registerToolTask`). This means:

- The MCP server creates a task entry in its in-memory store (TTL 15 minutes).
- The tool handler returns immediately with a task handle (`taskId`, `status: "working"`).
- A background coroutine drives the upstream HTTP call.
- When the upstream call resolves or fails, the task transitions to `completed` (or `cancelled` if the client cancelled it).
- The client polls via `tasks/get` until it sees a terminal state, then fetches the result via `tasks/result`.

### Task states

| State | Meaning |
|---|---|
| `working` | Task created; upstream call in flight |
| `completed` | The call is over and its result is available. A refusal or failure carries `isError: true` on the result ([why](../protocol/mcp-tools.md#refusals-and-failures)) |
| `failed` | Defined by the task API; `interact` and `ask` do not use it |
| `cancelled` | Client sent `tasks/cancel` before completion |

### `pending_approval` extension

When the gateway parks an interaction waiting for owner approval (ADR-0054), the agent response payload includes `status: "pending_approval"`. The MCP task remains `completed` from the protocol's perspective — the calling agent must inspect the payload and decide whether to re-poll the interaction or surface the approval request to the user.

## Using async mode from a calling agent

The tools are always async when the client advertises task capabilities (the SDK handles this automatically based on the `execution: { taskSupport: "optional" }` declaration). When the client does not support tasks, the tool falls back to synchronous behaviour.

### Example: interact with polling

```python
# 1. Call interact — returns a task handle when the client supports tasks.
result = await mcp.call_tool("interact", {
    "agent_id": "agent-uuid-here",
    "engagement_level": "assistant",
    "payload": {"query": "Summarise our Q2 pipeline"},
})
# result.task_id is present when async mode was used

task_id = result.task_id

# 2. Poll until terminal.
import asyncio

while True:
    status = await mcp.get_task(task_id)
    if status.status in ("completed", "failed", "cancelled"):
        break
    await asyncio.sleep(2)

# 3. Read result.
if status.status == "completed":
    payload = await mcp.get_task_result(task_id)
    print(payload)
```

### Example: cancel a slow task

```python
task_id = result.task_id

# Abort after 10 seconds if the agent hasn't replied.
await asyncio.sleep(10)
await mcp.cancel_task(task_id)
```

The task becomes `cancelled` at once and stays that way: a reply that arrives later is discarded, and `tasks/result` returns an error because there is no result.

Within about 250 ms the MCP server also aborts that task's request to the concierge. Other tasks are not affected.

The concierge then ends its own request to the gateway, and the gateway stops what it was doing for that request:

- A model call that is under way for an `interact` is dropped. For a partner-hosted runtime, the gateway drops its request to the runtime; whether the runtime stops is up to the runtime.
- The `interact` is recorded as `cancelled`, and each model call that had finished is metered. A call still under way is not metered: its token counts never arrive, so the gateway does not estimate them, though the model vendor may still charge for it. [The API reference](../protocol/api.md#post-v1interactions) says what the record holds.
- Cancelling does not undo anything already saved. An `ask` question the gateway has stored is not withdrawn.

## System-prompt guidance for the concierge

The Collective concierge (`ADR-0061`) drives `interact` calls on behalf of the calling partner. When the concierge calls `interact` in a client that supports task polling, it should:

1. Call `interact` — receive a task handle.
2. Loop: call `tasks/get` every 2 seconds until `status` is terminal.
3. If `status == "completed"`: extract the result and continue the chat loop.
4. If the result payload contains `status: "pending_approval"`: surface a message to the partner that the interaction is awaiting owner approval, and suggest they check back later or re-poll.
5. If the result has `isError: true`: tell the partner it did not happen.

The `pollInterval` hint (2 000 ms) is baked into the task store entry; well-behaved MCP clients respect it.

## In-memory store and TTL

Task state lives in the MCP adapter process (not in Postgres). Entries expire after 15 minutes. This is intentional for Phase 4 (single-process local dev). Phase 5 externalisation to Redis or a `mcp_tasks` Postgres table is flagged in ADR-0064.

**Implication:** if the MCP adapter process restarts, in-flight tasks are lost. The calling agent will see `tasks/get` return `not found` and should treat that as a terminal failure, re-issuing the `interact` call if appropriate.
