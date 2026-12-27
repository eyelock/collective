# ADR-0194: Run control — per-run limits and loop detection for agent answers

**Status:** Accepted
**Implementation:** Not started — design-only
**Date:** 2026-12-19 (decisions taken 2026-12-20)
**Builds on:** the bounded tool loop (`services/gateway/tool_loop.go`), ADR-0117/0119 (true-cost ledger and price book — what a cost limit reads), the kill switch ([collective #53](https://github.com/eyelock/collective/issues/53) — the `stopped` hand-to-human path a limit reuses), interaction traces ([collective #49](https://github.com/eyelock/collective/issues/49) — where a limit stop is recorded)
**Relates:** ADR-0184 (budget caps — per tenant and per month; this ADR is per run), ADR-0187 (skill autonomy ladder — per-deployment policy; limit stops are evidence it may read later), ADR-0186 (skill versions — the per-skill key once it lands)

---

## Context

An agent answer is now a bounded tool loop: the gateway calls the model, runs the tools it asks for, feeds the results back and repeats. Its only bound is one hard-coded constant, `defaultMaxToolIterations = 5` model calls, and the last of those calls forbids tool use so the model must answer; if it still gives no text, the asker gets `toolCapNotice` ("I couldn't finish within the tool-call limit for this answer."). Nothing else bounds a run:

- **No limit on tool calls.** One model call may ask for any number of tools; the cap counts model calls only.
- **No limit on time, and a timeout gap.** Each model call has a 30-second HTTP client timeout (`services/gateway/llm.go`, `services/gateway/openai.go`), so five calls can take minutes, while the gateway's HTTP server has a 10-second `ReadTimeout` and `WriteTimeout` (`services/gateway/main.go`). Only the forums SSE stream clears its write deadline (`services/gateway/internal/forums/stream.go`); `POST /v1/interactions` does not. A run against `develop` with a stand-in model has shown the result ([collective #242](https://github.com/eyelock/collective/pull/242)): at 11 and at 31 seconds the caller got an empty reply. A change that closes the gap is proposed in that pull request, open and not merged when this was written. §1 says what the build must hold before it sets `max_wall_seconds`.
- **No limit on tokens or cost per run.** Budget caps (ADR-0184, [collective #67](https://github.com/eyelock/collective/issues/67), not built and in no release yet) are per collective, partner or agent and per month; one runaway run can spend up to a tenant's cap.
- **No loop detection.** A model that calls the same tool with the same arguments again and again burns all five iterations.
- **No owner control and no typed reason.** The cap is a constant, not a setting, and a run that hits it returns ordinary text with status `ok`; nothing records why it stopped.

Unbounded consumption is one of the common risks of LLM applications, and the agent runner must stop a bad run before it costs or harms anything. Today `agentToolSource` returns no tools, so the loop has nothing real to call yet; the retrieve tool ([collective #61](https://github.com/eyelock/collective/issues/61), in no release yet) is the first. Building run control now, in v0.12, means every tool arrives already bounded.

**What a run is here.** A run is one agent answer: one `invokeAgent` call, from the first model call to the final answer, however many model and tool calls it makes. A step is one model call. Other loops are out of scope except where §6 says: the Concierge's own loop (`MAX_TOOL_ITERATIONS = 10`, `services/concierge/src/chat.ts`) and a partner runtime (`services/gateway/runtime.go`), whose inside Collective cannot see; its existing invoke timeout is its only run limit.

## Decision

**Every agent answer runs under a set of per-run limits, resolved before the first model call and checked by the loop before each model call and each tool call. A run that reaches a limit, or repeats itself, stops cleanly with a typed reason, is recorded on its trace, and is handed on as §4 says.**

### 1. The limits

| Limit | Counts | Default | Checked |
|---|---|---|---|
| `max_steps` | model calls in the run | 5 (today's constant) | before each model call |
| `max_tool_calls` | tool calls in the run, across all steps | 10 | before each tool call |
| `max_wall_seconds` | wall-clock time from the first model call | 60, once the gateway timeout gap is closed (below) | a run-scoped `context.WithTimeout` |
| `max_tokens` | input + output tokens over all steps | 50,000 | before each model call |
| `max_cost_usd` | cost of the run so far, priced from the price book (ADR-0117 §3) | $0.50 | before each model call |

A turn is not a separate limit: turns are steps, since inside one answer a turn and a model call are the same thing. Limits on a multi-turn thread (a review or consultancy) are out of scope; those have their own expiry.

**The gateway timeout gap: the build checks it first.** The time limit is only honest if the caller can receive an answer that takes as long as the limit allows. Before the time limit ships, the build must:

1. Prove, with a test that would fail if the claim were false, what a `/v1/interactions` caller gets today when the answer takes longer than the server's 10-second `WriteTimeout` (a stub model that sleeps past it is enough), and whether the model calls go on after the write has failed.
2. Close the gap on every path that reaches `invokeAgent`: either clear or extend the write deadline for the run, as the forums stream does (`http.NewResponseController(w).SetWriteDeadline`, through `statusWriter.Unwrap`), set to `max_wall_seconds` plus a margin, or bound the run under the server deadline. Whichever is chosen, the run's context is cancelled when its time limit or the request ends, so no model call is paid for after nobody can receive its answer.
3. Set the `max_wall_seconds` default (60 in the table) to fit the outcome, and say so on the pull request. No layer (§2) may set a time limit longer than the gateway can deliver.

Where this stands: [collective #242](https://github.com/eyelock/collective/pull/242) (open, not merged) shows the first half of point 1. For point 2 it bounds an agent run at 2 minutes, moves the run's own write deadline past that bound, has the model clients wait 2 minutes instead of 30 seconds, gives the web service's page actions 2 minutes 20 seconds to reply, and tests that the model call stops when the caller leaves. It suggests keeping the 60-second default. If it lands in that form, a `max_wall_seconds` above 120 needs that bound moved first. The build checks what has landed, not this paragraph.

**Token and cost limits are checked before the call, on a worst case**, in ADR-0184's style: spent so far (from each call's actual usage) plus the next call's worst case (its input estimate plus `MaxTokens` of output, priced at the resolved model's rate). If that would pass the limit, the run stops before paying for the call. The estimate is deliberately high, so a run never overshoots a cost limit; it may stop one call early.

### 2. Where limits are set

Limits resolve in layers, and the tightest wins:

1. **Platform defaults**, the table in §1, held as platform settings behind the ADR-0150 platform model admin role.
2. **A collective ceiling**, set by a collective admin: no agent in the collective may run with a looser limit.
3. **An agent's limits**, set by its owner, within the ceiling.
4. **A skill deployment's limits** (agent, skill; the skill version once ADR-0186 lands), set by the owner, used when the ask is routed to that skill (ADR-0159 slice 2, ADR-0187 §3), within the agent's.

A limit left unset at a layer inherits the layer above. Settings live in `collective_*_settings` tables until ADR-0175 lands. Changes are audited like the other agent settings.

### 3. Loop detection

A tool call's fingerprint is its tool name plus its arguments, canonicalised (JSON keys sorted, whitespace dropped). Within one run:

- **The second identical call is not run again.** The loop returns the earlier result, marked as a repeat ("You already called `<tool>` with these arguments; the result is unchanged."), so the model can change course and the tool is not paid for twice.
- **The third identical call stops the run** with reason `loop_detected`.

### 4. What happens when a run stops

A stopped run never returns a partial answer as if it were finished. The gateway returns a typed status with a reason code (`limit_steps`, `limit_tool_calls`, `limit_time`, `limit_tokens`, `limit_cost`, `loop_detected`) on `apitypes.InteractResponse`, beside the `stopped` status the kill switch will give, and then:

- **When the ask has a human fallback** (an agent a partner owns), it is handed to a human the way the kill switch ([collective #53](https://github.com/eyelock/collective/issues/53)) will hand on a stopped agent: the ask becomes a question-engagement item in the owner's inbox, with the reason and the partial work attached for the owner only, and the asker is told a human will answer. This is the ladder's `off` behaviour (ADR-0187 §1), as for budget exhaustion (ADR-0187 §8).
- **When it has none** (an agent the collective owns, which has no individual owner and takes no questions (ADR-0094); eval and harness runs; the MCP `interact` tool with no human behind it), it fails honest: the typed reason and a readable message, never the canned reply. Eval runs score a limit stop as a failure of the run, not an error of the harness.

Every model call already made keeps its ledger row (the loop already hands back a partial response for that).

### 5. Recording

- **The trace** ([collective #49](https://github.com/eyelock/collective/issues/49)): the run span carries the resolved limits and their source layer, and a limit stop adds a span event `run.limit` with the limit, its value, the count reached and the reason code. A repeated tool call adds `run.tool_repeat`.
- **The interaction record** carries the reason code beside the existing `calls` summary.
- **Notifications:** none per run. An owner sees limit stops in the hand-off item and on the agent's activity; a later slice may alert on a rate of them.
- Limit stops are evidence the ladder may read later (ADR-0187 §7 demotion); this ADR adds no automatic demotion.

### 6. Scope

- **In:** every agent answer through the gateway's tool loop, on every path that reaches `invokeAgent` (the same paths the kill switch has to cover).
- **Single-shot answers** (no tools) are runs of one step: the time, token and cost limits still apply.
- **The Concierge** keeps its own loop and cap; it adopts the reason codes when it is next touched, not in this ADR.
- **Partner runtimes**: only the existing invoke timeout applies; a timeout is reported with `limit_time`.

## Decisions taken

Each was put with options and a recommendation; each was answered on 2026-12-20 with the recommended option, and the text above is written to it.

1. **Where limits are set:** layered, tightest wins: platform defaults, collective ceiling, agent, skill deployment (§2).
2. **Which limits v0.12 counts:** five: steps, tool calls, wall time, tokens and cost; turns folded into steps; tokens and cost checked before each call on a worst case (§1).
3. **What happens when a limit stops a run:** hand to a human through the kill switch's path with a typed reason; fail honest where no human is behind the ask (§4).
4. **Loop detection:** nudge, then stop: the second identical call returns the earlier result marked as a repeat; the third stops the run with `loop_detected` (§3).

## Consequences

- Every tool added later (retrieve, MCP tools) is bounded from its first day, with no work of its own.
- A runaway run costs at most its cost limit, well before any monthly budget is reached; ADR-0184 still guards the month.
- Owners and collective admins get settings they must understand; defaults are chosen so most never touch them.
- A worst-case pre-call estimate can stop a run one call early; that is the price of never overshooting.
- Closing the gateway timeout gap changes how long `/v1/interactions` may hold a connection; callers with their own shorter timeouts (the CLI, the web UI, MCP clients) may need theirs raised to match.

## Rejected

- **A cost limit checked only after each call.** Simpler, but overshoots by up to one call's worst case, which a cost limit exists to prevent.
- **Enforcing run limits in the provider adapters.** The adapters see one call, not a run.
- **Folding run limits into budget caps (ADR-0184).** Budgets are monthly and per tenant, read from an asynchronous ledger; run limits are synchronous and per answer. They share the price book, not the mechanism.
