<!-- audience: user -->
# MCP Tools Reference

The Collective exposes its platform capabilities as an MCP tool catalogue. The same tools and resources are served by two transport binaries that share the `@collective/mcp-tools` package:

| Adapter | Transport | Port | Token source |
|---|---|---|---|
| `adapters/collective-mcp` | Streamable HTTP + SSE | 7201 | Inbound `Authorization: Bearer` header |
| `adapters/mcp-stdio` | stdio (JSON-RPC 2.0) | — | `COLLECTIVE_TOKEN` env or `~/.collective/token` |

The tool logic (HTTP routing, schema, response shaping) lives once in [`adapters/mcp-tools/src/tools.ts`](https://github.com/eyelock/collective/blob/main/adapters/mcp-tools/src/tools.ts) (+ `tools_brokerage.ts` for the async task tools and `resources.ts` for resources). Tools call the concierge over HTTP, except `usage`, which calls the meter.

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

## Refusals and failures

A tool result answers one question first: did the call do what was asked?

1. **Yes: an ordinary result.** This includes "accepted and waiting" (`pending_approval`, a question sent). It also includes a partly successful answer, such as a probe where some agents did not reply.
2. **No: `isError: true`.** This is the same for a denial, a refusal (bad input, already answered, rate limited) and a failure (a service is down).
3. **The body says why:** `{ "status": "…", "reason": "…" }`. The reason is the platform's own words. An `interact` or `ask` run that fails gives the gateway's `result.error` as its reason; `rate_limited` and `denied:partner_payment` have a fixed sentence each. The body never holds an empty list beside it. When the platform could not be reached, or answered a server error without a reason, `status` is `error` and the reason is a fixed sentence; the detail goes to the adapter's log.
4. **A denied agent and a missing agent read the same.** On `interact` and `ask`, both give the neutral text `{ "status": "unavailable", "guidance": "…" }` with no reason, and both carry `isError`.
5. **A JSON-RPC error is only for a request that did not reach a tool,** such as a malformed request. A resource read has no `isError`, so a refused or failed read is also a JSON-RPC error: see [Refused and failed reads](#refused-and-failed-reads).

The MCP SDK words two refusals itself: an unknown tool name, and arguments that do not match a tool's input schema. Both have `isError: true` and a plain-text message instead of the body above.

`interact` and `ask` succeed only with status `ok` or `pending_approval`. The gateway answers HTTP 200 for some refusals, so every other status is a "no".

**One exception to the MCP specification:** a refused or failed `interact` or `ask` task ends `completed`, with `isError` on its result, not `failed`. The MCP SDK client does not fetch the result of a failed task, so the reason would be lost.

## Async task mode (ADR-0064)

`interact` and `ask` are registered as MCP **task tools**: the call returns immediately with a task handle (`taskId`, `status: "working"`); a background coroutine drives the upstream HTTP call; the client polls `tasks/get` until a terminal state (`completed` / `failed` / `cancelled`; a refusal is `completed` with `isError`, see [Refusals and failures](#refusals-and-failures)), then fetches the result via `tasks/result`. Tasks live in an in-memory store with a **15-minute TTL**. An approval-gated interaction (FR31) completes the *task* with `status: "pending_approval"` in the payload — the calling agent decides whether to re-poll the interaction or surface the approval to the user. See the [async-tasks tutorial](../feature-reference/async-tasks.md).

## Pagination

List-shaped tools (`discover`, `list_members`, `notifications`, `usage`) take optional `cursor` + `limit` (1–100, default 50) arguments and return `nextCursor` when more rows exist. Cursors are opaque (base64 offsets).

## Tools

### `discover`

Search the registry through the concierge.

```json
{ "name": "discover", "arguments": { "q": "joke", "owner": "kai", "cursor": "…", "limit": 50, "record_demand": false } }
```

All arguments optional. `q` matches agent name and description. `owner` keeps only the agents owned by that Partner username (case-insensitive). `record_demand: false` keeps a search with no match out of the unmatched-demand report. Returns the concierge `/v1/concierge/discover` body (plus `nextCursor`) wrapped under MCP content.

### `list_members`

List Partners in the collective (username + partner_id). Arguments: `skill?`, `cursor?`, `limit?`. `skill` is a case-insensitive substring match against each member's profile skills.

### `get_agent`

Fetch one agent by ID.

```json
{ "name": "get_agent", "arguments": { "agent_id": "<uuid>" } }
```

### `my_context`

The authenticated Partner's projects, the tasks they can see, their open reviews and their accepted consultancies. Tasks are not limited to the Partner's own: they include, for example, other people's tasks in projects the Partner can read.

```json
{ "name": "my_context", "arguments": { "area": "tasks" } }
```

`area` is optional: `projects`, `tasks`, `reviews` or `consultancies`. Without it the result is counts only (`projects`, `tasks_open`, `reviews_open`, `consultancies_active`). With it the result lists that one area. The task, review and consultancy counts and lists cover at most the first 50 of each; the task list includes done tasks, which `tasks_open` leaves out. An area that could not be read is never shown as empty: the summary leaves out its count and names it in `unavailable`, and a call for that area returns `status: "error"` with a `reason`. The HTTP adapter caches a complete result per Partner for the Partner's context cache TTL; the stdio adapter does not cache.

### `my_usage`

The authenticated Partner's own daily interaction counts (by agent and status) and LLM spend. No arguments. Read-only. The HTTP adapter caches the result for 2 minutes.

```json
{ "name": "my_usage", "arguments": {} }
```

### `my_profile`

The authenticated Partner's own `bio` and `skills`. No arguments. Read-only.

```json
{ "name": "my_profile", "arguments": {} }
```

### `my_workspace_defaults`

The authenticated Partner's own `timezone` and `default_engagement_level`. No arguments. Read-only.

```json
{ "name": "my_workspace_defaults", "arguments": {} }
```

### `my_notification_prefs`

The authenticated Partner's own `digest_frequency`. No arguments. Read-only.

```json
{ "name": "my_notification_prefs", "arguments": {} }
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

A denial has `isError: true` and the task result `{ "status": "unavailable", "guidance": "…" }`, with no reason. A missing agent gives the same result. See [Refusals and failures](#refusals-and-failures).

### `ask` (task tool)

Submit a question to a Partner via their agent. The agent is NOT invoked; the target Partner answers later. **Async**: returns a task handle.

```json
{ "name": "ask", "arguments": { "agent_id": "<uuid>", "question": "Got time to debug a CSS issue?" } }
```

The task result carries the gateway's submission response, including the `question_id` the asker can poll on later. A refused question follows [Refusals and failures](#refusals-and-failures).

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

All filters optional and combinable. Returns the meter `/v1/usage` body. An admin (`collective:admin`) sees every agent in the collective. A member sees the agents they own, their own calls to other members' agents, and collective-owned agents.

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

## Tools that ask for confirmation

`update_my_profile`, `set_workspace_defaults`, `set_notification_prefs`, `escalate_engagement`, `invite_or_assign_role` and `grant_agent_acl` work in two calls. Each takes three optional arguments, and a call uses one of them:

| Argument | Effect |
|---|---|
| `patch` (object) | Propose. Nothing changes. Returns `{ "diff": …, "confirm_token": "…" }`, where `diff` maps each item to `{ "from", "to" }`. |
| `confirm_token` (string) | Confirm. Carries out the proposed change and returns the platform's response. |
| `discard_token` (string) | Drop the proposal without changing anything. Pass the `confirm_token` value here. Returns `{ "discarded": true }`. |

A token lasts 5 minutes, works once, and only for the Partner who made the proposal. It is held in the adapter process, so restarting the adapter loses it. An expired or used token, a rejected proposal and a refused confirm are all a "no": see [Refusals and failures](#refusals-and-failures). The token is spent even when the confirm is refused, so propose again.

The web chat shows the diff as a card with Confirm and Discard actions. Another MCP client should show the `diff` to the Partner, then call the same tool again with the token.

### `update_my_profile`

Edit the caller's own profile. Changes nothing until confirmed with `confirm_token`.

```json
{ "name": "update_my_profile", "arguments": { "patch": { "bio": "…", "skills": ["go", "postgres"] } } }
{ "name": "update_my_profile", "arguments": { "confirm_token": "<token>" } }
```

`patch` accepts `bio` (string) and `skills` (array of strings). `skills` replaces the whole list.

### `set_workspace_defaults`

Edit the caller's own workspace defaults. Changes nothing until confirmed with `confirm_token`.

```json
{ "name": "set_workspace_defaults", "arguments": { "patch": { "timezone": "Europe/London", "default_engagement_level": "review" } } }
{ "name": "set_workspace_defaults", "arguments": { "confirm_token": "<token>" } }
```

`patch` accepts `timezone` (IANA zone name) and `default_engagement_level` (`assistant`, `probe`, `question` or `review`).

### `set_notification_prefs`

Set how often the caller receives notification digests. Changes nothing until confirmed with `confirm_token`.

```json
{ "name": "set_notification_prefs", "arguments": { "patch": { "digest_frequency": "daily" } } }
{ "name": "set_notification_prefs", "arguments": { "confirm_token": "<token>" } }
```

`patch` accepts `digest_frequency`: `realtime`, `daily` or `off`.

### `escalate_engagement`

Open a review with an agent, or record a consultancy intent. Does nothing until confirmed with `confirm_token`.

```json
{ "name": "escalate_engagement", "arguments": { "patch": { "target_level": "review", "agent_id": "<uuid>", "topic": "…", "text": "…" } } }
{ "name": "escalate_engagement", "arguments": { "confirm_token": "<token>" } }
```

| `patch` field | `target_level: "review"` | `target_level: "consultancy"` |
|---|---|---|
| `target_level` | required | required |
| `agent_id` | required | optional |
| `topic` | required | — |
| `text` (opening message) | required | — |
| `use_case` | — | required |
| `expected_value` | — | optional |
| `source_kind`, `source_id` | optional, both or neither: continues from an earlier ask. `source_kind` must be `ask` and `source_id` that ask's interaction id (a UUID). Both are checked only on confirm | — |

A consultancy intent is a signal only: no agent is invoked and nothing is billed. When the agent belongs to another Partner, the diff names its owner.

### `invite_or_assign_role`

Bring a rolodex card into the caller's workspace, or change a member's role. Does nothing until confirmed with `confirm_token`. Only the workspace owner can do either.

```json
{ "name": "invite_or_assign_role", "arguments": { "patch": { "action": "invite", "card_name": "Jane Doe" } } }
{ "name": "invite_or_assign_role", "arguments": { "patch": { "action": "assign_role", "username": "kai", "role_slug": "workspace.co_admin" } } }
{ "name": "invite_or_assign_role", "arguments": { "confirm_token": "<token>" } }
```

`action` is `invite` or `assign_role`. `invite` takes `card_name` and creates an invitation for that card; it does not add the person. The confirm response carries a one-time `token` for the activation link, returned only this once, so keep it. The person becomes an Associate when they accept the invitation. The card must be active and have a valid contact email, and both are checked only on confirm. `assign_role` takes `username` (an existing member) and `role_slug`; the only role it grants is `workspace.co_admin`.

### `grant_agent_acl`

Grant access to one of the caller's own agents. Changes nothing until confirmed with `confirm_token`.

```json
{ "name": "grant_agent_acl", "arguments": { "patch": { "agent_name": "faq-bot", "subject_type": "partner", "partner_username": "kai", "level": "full", "reason": "onboarding" } } }
{ "name": "grant_agent_acl", "arguments": { "confirm_token": "<token>" } }
```

| `patch` field | Value |
|---|---|
| `agent_name` | required: the name of an agent the caller manages |
| `subject_type` | required: `open` (everyone), `collective` or `partner` |
| `partner_username` | required when `subject_type` is `partner` |
| `level` | required: `full`, `bounded` or `denied` |
| `reason` | optional |

The diff includes `partners_affected`, the number of Partners whose access level changes.

## Eval tools (ADR-0198)

Five tools run a skill's or an agent's saved evals and edit a skill's draft. **No tool makes a draft live, and no tool changes a suite.** They use the Partner's own sign-in, with the same rights as the web UI. An `evals:run` access token does not work over MCP.

`run_evals` and `save_skill_draft` take two calls, with `patch`, then `confirm_token` or `discard_token`, under the rules of [Tools that ask for confirmation](#tools-that-ask-for-confirmation). The first call changes nothing.

| Tool | Arguments | Result |
|---|---|---|
| `list_eval_suites` | `limit?`, `cursor?` | `{ suites, nextCursor? }`: the skills and agents that have evals and that the Partner may run, each with its newest run |
| `run_evals` | `patch`, `confirm_token` or `discard_token` | First the run, the estimate, the models and who pays; then the run id |
| `get_eval_run` | `kind`, `id`, `run_id?` | The run's state; without `run_id`, the newest run. A finished run has `cases_total`, `failed_cases` (each with its `reason`) and the actual cost |
| `get_skill_draft` | `skill_id` | `{ skill_id, name, description, body, revision }` |
| `save_skill_draft` | `patch`, `confirm_token` or `discard_token` | First what changes; then `{ "status": "ok" }` |

### `run_evals`

```json
{ "name": "run_evals", "arguments": { "patch": { "kind": "skill", "id": "<uuid>", "tier": "silver" } } }
{ "name": "run_evals", "arguments": { "confirm_token": "<token>" } }
```

`kind` is `skill` or `agent`. For a skill, `tier` is `silver` (default) or `bronze`, and `ignore_hints: true` starts a silver run despite hints on the description. A skill run tests the draft; an agent run tests what is live. The confirm call is refused, with the new estimate, if the suite, a model or who pays has changed, and nothing runs. The start request is sent once. A run whose cases fail is an ordinary result, not a refusal: read it with `get_eval_run`.

A silver or agent run answers at once with its `run_id`. A bronze run answers when it is over. A client commonly stops waiting after 60 seconds, so after 45 seconds the confirm answers `run_status: "running"` with no `run_id`. The run goes on and is paid for once. While it runs, another bronze confirm for the same skill by the same Partner is refused, and `get_eval_run` without `run_id` answers `running`; after that it returns the finished run. The Concierge keeps this in memory, so a restart of it forgets the run and ends the request to the gateway. With `ignore_hints`, the chat's confirmation card says that the hints are ignored.

### `save_skill_draft`

```json
{ "name": "save_skill_draft", "arguments": { "patch": { "skill_id": "<uuid>", "revision": "<from get_skill_draft>", "body": "…" } } }
{ "name": "save_skill_draft", "arguments": { "confirm_token": "<token>" } }
```

`patch` takes `skill_id`, `revision` and any of `name`, `description` and `body`. It needs the right to edit the skill. If another person saved since that `revision` was read, the save is refused and nothing is lost.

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

### Refused and failed reads

A resource read that is refused or fails is a JSON-RPC error, never content. `data` holds the URI: `{ "uri": "…" }`.

| The platform's answer | `code` | `message` |
|---|---|---|
| HTTP 403 or 404 | `-32002` | `Resource not found` |
| Any other failure, which includes a reply that is not JSON and a network error | `-32603` | `the resource could not be read` |

A denial and a missing resource read the same, and neither gives the platform's reason. The detail of a failure goes to the adapter's log. `-32002` is the code of the 2025-11-25 [specification](https://modelcontextprotocol.io/specification/2025-11-25/server/resources); its 2026-07-28 revision replaces it with `-32602`.

A malformed id in a resource template URI is refused before any request, with `-32603`, a message such as `invalid agent_id: expected a UUID`, and no `data`.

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
2. Return the backend's answer through `respond(response, body)`, and a thrown error through `failed(tool, err)`, so that a refusal carries `isError` ([`result.ts`](https://github.com/eyelock/collective/blob/main/adapters/mcp-tools/src/result.ts)).
3. Add a test case to `adapters/mcp-tools/src/tools.test.ts` (update the tool-count assertion too), and add the tool to the table in `refusals.test.ts`, which fails until you do.
4. Document here.

Both transports pick it up automatically — no changes needed in the transport binaries.
