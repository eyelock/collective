# Manual Test Plan

Index of every test ID across the tutorials. Each ID corresponds to one assertion in the matching E2E script.

When a CI run reports `Failed IDs: T2.4 T2.10`, look the IDs up here to find which tutorial section to read.

## Tutorial 0 — Health (prerequisite)

Script: [`tests/e2e/00-health.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/00-health.sh)

| ID | Test |
|---|---|
| T0.1 | Postgres container is healthy |
| T0.2 | Keycloak realm `collective` reachable via OIDC discovery |
| T0.3 | Registry `/health` returns ok |
| T0.4 | Gateway `/health` returns ok |
| T0.5 | Concierge `/health` returns ok |
| T0.6 | Meter `/health` returns ok |

## Tutorial 1 — First Interaction

Script: [`tests/e2e/01-first-interaction.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/01-first-interaction.sh) · Doc: [01](./first-interaction.md)

| ID | Test |
|---|---|
| T1.1 | Acquire [Kai](./README.md#personas)'s token via Keycloak password grant |
| T1.2 | JWT payload `partner_id` matches Kai's UUID |
| T1.3 | JWT `iss` is the collective realm URL |
| T1.4 | JWT `aud` is the `collective-platform` client |
| T1.5 | Concierge `GET /v1/concierge/discover` returns both seed agents |
| T1.6 | Discover response identifies caller as Kai |
| T1.7 | `GET /v1/concierge/discover?q=joke` returns exactly one agent |
| T1.7b | …and that agent is `tell-me-a-joke` |
| T1.8 | `POST /v1/concierge/broker` for joke returns HTTP 200 |
| T1.9 | Broker response `status == "ok"` |
| T1.10 | Broker response `interaction_id` is UUID-shaped |
| T1.11 | Broker response carries the joke text |
| T1.12 | Outbox grew by exactly 1 within the test window |
| T1.13 | Interactions grew by exactly 1 |
| T1.14 | The new interaction reflects Kai as caller and `ok` status |

## Tutorial 2 — Access Control

Script: [`tests/e2e/02-access-control.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/02-access-control.sh) · Doc: [02](./access-control.md)

| ID | Test |
|---|---|
| T2.1 | No Authorization header → concierge 401 |
| T2.2 | Garbage token → concierge 401 |
| T2.3 | Garbage token → gateway 401 (defence in depth) |
| T2.4 | Signature-tampered token → gateway 401 |
| T2.5 | [Sam](./README.md#personas) → joke (open access) returns 200 |
| T2.6 | …with `agent_name == "tell-me-a-joke"` |
| T2.7 | Kai → secret (owner override) returns 200 |
| T2.8 | …carrying the secret payload |
| T2.9 | Sam → secret (denied) returns 403 |
| T2.10 | …reason is "open deny" |
| T2.11 | …denied interaction still recorded for audit |
| T2.12 | Registry `/access` for Kai+secret returns allowed=true |
| T2.13 | …reason is `owner` |
| T2.14 | Registry `/access` for Sam+secret returns allowed=false |
| T2.15 | …reason is `open deny` |
| T2.16 | Registry `/access` for Sam+joke returns allowed=true |
| T2.17 | …reason is `open full` |

## Tutorial 3 — Observability

Script: [`tests/e2e/03-observability.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/03-observability.sh) · Doc: [03](./observability.md)

| ID | Test |
|---|---|
| T3.1 | Outbox grew by exactly 3 after 3 broker calls |
| T3.2 | Interactions grew by exactly 3 (logger drained the outbox) |
| T3.3 | No outbox events remain unprocessed |
| T3.4 | Every interaction has an `engagement_level` tag |
| T3.5 | Meter checkpoint has advanced into the test window |
| T3.6 | `usage_aggregates(kai, joke, ok)` grew by exactly 2 |
| T3.7 | `usage_aggregates(sam, secret, denied)` grew by exactly 1 |
| T3.8 | Meter `/v1/usage?partner=KAI` returns only Kai's buckets |
| T3.9 | Meter `/v1/usage?status=denied:open%20deny` includes Sam's denial |

## Tutorial 4 — Architecture Walkthrough

Docs only — no automated tests. See [04](./architecture-walkthrough.md).

## Tutorial 5 — MCP Stdio Server (collective-mcp)

Script: (manual — TypeScript stdio adapter, no automated twin yet) · Doc: [05](./termq-adapter.md)

| ID | Test |
|---|---|
| T5.1 | `initialize` returns server info + protocol version |
| T5.2 | `tools/list` returns exactly three tools (discover / interact / usage) |
| T5.3 | `tools/call discover` forwards the query and wraps the upstream response |
| T5.4 | `tools/call interact` brokers through the gateway and returns the agent's response |
| T5.5 | A 403 denial from the gateway flows through as structured data, not as an MCP error |
| T5.6 | `tools/call usage` queries the meter with all filter combinations |

The Go integration test (`TestSubprocess_FullHandshakeAndToolCall`) builds the binary, spawns it as a subprocess, sends the same sequence against a fake upstream (`httptest.NewServer`), and asserts both the JSON-RPC envelopes and the call counts. Unit tests (`mcp_test.go`, `tools_test.go`, `client_test.go`) cover dispatch behaviour, tool definitions, and HTTP client edge cases.

## Tutorial 6 — Capability Probes (PRD FR20)

Script: [`tests/e2e/06-capability-probes.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/06-capability-probes.sh) · Doc: [06](./capability-probes.md)

| ID | Test |
|---|---|
| T6.1 | POST /v1/concierge/probe without auth → 401 |
| T6.2 | Kai probes joke-shaped query → 200 with 2 candidates |
| T6.3 | …response identifies caller as Kai |
| T6.4 | …first candidate is the joke agent (highest confidence) |
| T6.5 | …joke agent reports can_handle=true |
| T6.6 | …joke agent confidence ≥ 0.8 |
| T6.7 | Sam probes secret-shaped query → secret returns 403 |
| T6.8 | …denied candidate carries reason='open deny' |
| T6.9 | …denied candidate ranked after allowed ones |
| T6.10 | agent_ids=[joke] narrows fan-out to exactly one candidate |
| T6.11 | Probe interaction recorded with engagement_level=probe |
| T6.12 | Latest interaction reflects probe:ok |
| T6.13 | probe → pick best → interact end-to-end returns the joke |

## Tutorial 7 — Questions (PRD FR27)

Script: [`tests/e2e/07-questions.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/07-questions.sh) · Doc: [07](./questions.md)

| ID | Test |
|---|---|
| T7.1 | Sam submits a question via /v1/concierge/broker engagement_level=question |
| T7.2 | …response carries a UUID question_id |
| T7.3 | …questions table grew by exactly 1 |
| T7.4 | …submission also recorded an interaction with engagement_level=question:ok |
| T7.5 | Missing payload.question → 400 |
| T7.6 | Whitespace-only question → 400 |
| T7.7 | Kai's /v1/inbox includes the new open question |
| T7.8 | …with asker_username=sam |
| T7.9 | [Noor](./README.md#personas)'s /v1/inbox does NOT include the question |
| T7.10 | Sam (asker) can GET /v1/questions/:id |
| T7.11 | Kai (target) can GET /v1/questions/:id |
| T7.12 | Noor (unrelated) gets 404 — silent denial |
| T7.13 | Sam answering her own question → 403 |
| T7.14 | Noor answering → 403 |
| T7.15 | Kai answering → 200 |
| T7.16 | Answering twice → 409 |
| T7.17 | After answer, status=answered |
| T7.18 | …answer text matches what Kai posted |
| T7.19 | Kai's /v1/inbox no longer includes the answered question |
| T7.20 | An interaction.executed event for the answer is in the log |

## Tutorial 8 — Notifications (PRD FR30, question-lifecycle subset)

Script: [`tests/e2e/08-notifications.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/08-notifications.sh) · Doc: [08](./notifications.md)

| ID | Test |
|---|---|
| T8.1 | Notifier service is healthy |
| T8.2 | Sam asks a fresh question |
| T8.3 | Kai's unseen notifications grew by 1 |
| T8.4 | …type is question_received |
| T8.5 | …carries the question_id |
| T8.6 | …preview = question text |
| T8.7 | Sam (asker) does NOT receive a question_received |
| T8.8 | Kai answers Sam's question → 200 |
| T8.9 | Sam's unseen notifications grew by 1 |
| T8.10 | …type is question_answered |
| T8.11 | …carries the same question_id |
| T8.12 | Marking a notification seen → 200 |
| T8.13 | Marking same one twice → 404 |
| T8.14 | Marking someone else's → 404 (silent) |
| T8.15 | mark_all_seen returns marked_seen > 0 |
| T8.16 | Subsequent default listing has 0 unseen |
| T8.17 | include_seen=true still shows the history |
| T8.18 | Re-running the projection doesn't duplicate notifications |

## Tutorial 9 — Safety Wrapping (PRD FR35 / FR36 / FR37)

Script: [`tests/e2e/09-safety-wrapping.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/09-safety-wrapping.sh) · Doc: [09](./safety-wrapping.md)

| ID | Test |
|---|---|
| T9.1 | Sam → joke (assistant) returns 200 |
| T9.2 | …response has a safeguards block |
| T9.3 | …ai_declaration mentions "AI" |
| T9.4 | …guidance_disclaimer mentions "professional advice" |
| T9.5 | …source_attribution names the agent + owner |
| T9.6 | …escalation_path = consultancy, agent_id matches |
| T9.7 | Probe response does NOT include safeguards |
| T9.8 | Question submission does NOT include safeguards |
| T9.9 | Denied assistant call returns "denied" |
| T9.10 | …no safeguards on denial |
| T9.11 | Outbox event for assistant-ok carries safeguards |
| T9.12 | Outbox event for probe does NOT carry safeguards |
| T9.13 | Repeated requests still wrapped (cannot be skipped per-request) |
| T9.14 | Payload-injected safeguards are ignored (cannot be spoofed) |

## Tutorial 10 — LLM-Driven Agents

Script: [`tests/e2e/10-llm-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/10-llm-agents.sh) · Doc: [10](./llm-agents.md)

The script branches on whether `ANTHROPIC_API_KEY` is set. T10.1–T10.3 run in both branches; T10.4–T10.7 are the canned-path assertions; T10.4–T10.8 are the LLM-path assertions (the IDs deliberately overlap — only one branch runs); T10.9–T10.10 are invariants.

| ID | Test |
|---|---|
| T10.1 | Registry exposes system_prompt |
| T10.2 | Joke agent's response_field is "joke" |
| T10.3 | Secret agent's response_field is "secret" |
| T10.4 (canned) | Canned path: joke returns 200 |
| T10.5 (canned) | …result.joke non-empty |
| T10.6 (canned) | …no tokens field |
| T10.7 (canned) | …safeguards still wrap (T9 contract holds) |
| T10.4 (LLM) | LLM path: joke returns 200 |
| T10.5 (LLM) | …result.joke non-empty (LLM-generated) |
| T10.6 (LLM) | …result.model identifies a Claude model |
| T10.7 (LLM) | …tokens.input + tokens.output = tokens.total > 0 |
| T10.8 (LLM) | …safeguards still wrap (T9 contract holds) |
| T10.9 | Probe path unchanged — still returns can_handle |
| T10.10 | Probe path does NOT include LLM tokens |

## Coverage gaps (deliberate, for now)

These behaviours exist but don't yet have a test ID:

- Multi-collective tenancy (single-collective Phase 1)
- LLM-driven discovery (text-search Phase 1)
- Capability probes (FR20) — no probe-level test yet
- Engagement spectrum *transitions* (probe → assistant → question → consultancy)
- Channel adapter parity (no inbound channel beyond CLI yet)

Each gets its own tutorial chapter as the corresponding feature lands.
