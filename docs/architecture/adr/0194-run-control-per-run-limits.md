# ADR-0194: Run control — per-run limits and loop detection for agent answers

**Status:** Accepted
**Implementation:** Not started — design-only
**Date:** 2026-12-19 (decisions taken 2026-12-20)
**Builds on:** the bounded tool loop (`services/gateway/tool_loop.go`), ADR-0117/0119 (true-cost ledger and price book — what a cost limit reads), the kill switch ([collective #53](https://github.com/eyelock/collective/issues/53) — the `stopped` hand-to-human path a limit reuses), interaction traces ([collective #49](https://github.com/eyelock/collective/issues/49) — where a limit stop is recorded)
**Relates:** ADR-0184 (budget caps — per tenant and per month; this ADR is per run), ADR-0187 (skill autonomy ladder — per-deployment policy; limit stops are evidence it may read later), ADR-0186 (skill versions — the per-skill key once it lands)
**Amends:** ADR-0150 (the platform model admin role also sets the platform's default run limits, §2)

---

## Context

An agent answer is now a bounded tool loop: the gateway calls the model, runs the tools it asks for, feeds the results back and repeats. Its bounds are hard-coded. The first is `defaultMaxToolIterations = 5` model calls, where the last of those calls forbids tool use so the model must answer; if it still gives no text, the asker gets `toolCapNotice` ("I couldn't finish within the tool-call limit for this answer."). The second is a time bound on the run. What is missing:

- **No limit on tool calls.** One model call may ask for any number of tools; the cap counts model calls only.
- **Only one fixed bound on time.** An agent run is bounded at 2 minutes (`modelRunTimeout`, `services/gateway/llm_deadline.go`, [collective #242](https://github.com/eyelock/collective/pull/242)). The run moves its request's write deadline 10 seconds past that bound, the model clients wait up to 2 minutes, and the run is cancelled if the request ends first. The gateway's other routes keep the server's 10-second timeouts, apart from the forums stream. A Partner runtime call has a shorter limit of its own, 30 seconds (`services/gateway/runtime.go`). No owner can set or tighten the bound on the run, and a model call it cuts off is handled like any other failed call, with nothing saying that time ran out.
- **No limit on tokens or cost per run.** Budget caps (ADR-0184, [collective #67](https://github.com/eyelock/collective/issues/67), not built and in no release yet) are per collective, partner or agent and per month; one runaway run can spend up to a tenant's cap.
- **No loop detection.** A model that calls the same tool with the same arguments again and again burns all five iterations.
- **No owner control and no typed reason.** The cap is a constant, not a setting, and a run that hits it returns ordinary text with status `ok`; nothing records why it stopped.

Unbounded consumption is one of the common risks of LLM applications, and the agent runner must stop a bad run before it costs or harms anything. Today `agentToolSource` returns no tools, so the loop has nothing real to call yet; the retrieve tool ([collective #61](https://github.com/eyelock/collective/issues/61), in no release yet) is the first. Building run control now, in v0.12, means every tool arrives already bounded.

**What a run is here.** A run is one agent answer: one `invokeAgent` call, from the first model call to the final answer, however many model and tool calls it makes. A step is one model call. Other loops are out of scope except where §6 says: the Concierge's own loop (`MAX_TOOL_ITERATIONS = 10`, `services/concierge/src/chat.ts`) and a partner runtime (`services/gateway/runtime.go`), whose inside Collective cannot see; its existing invoke timeout is the limit that applies to it.

## Decision

**Every agent answer runs under a set of per-run limits, resolved before the first model call and checked by the loop before each model call and each tool call. A run that reaches a limit, or repeats itself, stops cleanly with a typed reason, is recorded on its trace, and is handed on as §4 says.**

### 1. The limits

| Limit | Counts | Default | Checked |
|---|---|---|---|
| `max_steps` | model calls in the run | 5 (today's constant) | before each model call |
| `max_tool_calls` | tool calls in the run, across all steps | 10 | before each tool call |
| `max_wall_seconds` | wall-clock time from the first model call | 60, inside the gateway's 2-minute bound (below) | a run-scoped `context.WithTimeout` |
| `max_tokens` | input + output tokens over all steps | 50,000 | before each model call |
| `max_cost_usd` | cost of the run so far, priced from the price book (ADR-0117 §3) | $0.50 | before each model call |

A turn is not a separate limit: turns are steps, since inside one answer a turn and a model call are the same thing. Limits on a multi-turn thread (a review or consultancy) are out of scope; those have their own expiry.

**The time limit must fit what the gateway can deliver.** It is only honest if the caller can receive an answer that takes as long as the limit allows. [collective #242](https://github.com/eyelock/collective/pull/242) closed the gateway's gap, where an answer slower than the server's 10-second `WriteTimeout` reached the caller as an empty reply. Of the three steps the time limit needs:

1. **Proving what a `/v1/interactions` caller gets: done.** The tests in `services/gateway/llm_deadline_test.go` serve the route with the server's own timeouts, require answers that take 11 and 31 seconds to reach the caller, and require the model call to stop when the caller leaves.
2. **Closing the gap on every path that reaches `invokeAgent`: done in the gateway, one check left outside it.** Every such run is bounded at 2 minutes, and a run inside a request moves that request's write deadline. In the web service, a page's write to the gateway gets 2 minutes 20 seconds to reply, but the Concierge drawer's ask and tool-action handlers set their own deadline of 2 minutes. That is no longer than one run's bound, and one Concierge turn can make several model and agent calls, so the build raises it or shows that the time limit fits inside it.
3. **Setting the default and enforcing the limit: left to the build.** The run's context takes `max_wall_seconds`, within the 2-minute bound. The `max_wall_seconds` default (60 in the table) stays or changes, and the pull request says which. No layer (§2) may set a time limit longer than the gateway can deliver: above 120 seconds, `modelRunTimeout` moves first, and the web service's deadlines with it.

**Token and cost limits are checked before the call, on a worst case**, in ADR-0184's style: spent so far (from each call's actual usage) plus the next call's worst case (its input estimate plus `MaxTokens` of output, priced at the resolved model's rate). If that would pass the limit, the run stops before paying for the call. The estimate is deliberately high, so a run never overshoots a cost limit; it may stop one call early.

### 2. Where limits are set

Limits resolve in layers, and the tightest wins:

1. **Platform defaults**, the table in §1, held as platform settings and set by the ADR-0150 platform model admin role. This ADR widens that role, which gated only the LLM catalogue, to set the platform's default run limits, and nothing else.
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

Each was put with options and a recommendation, and the text above is written to the answers. The first four were answered on 2026-12-20 with the recommended option; the fifth was answered on 2026-12-28.

1. **Where limits are set:** layered, tightest wins: platform defaults, collective ceiling, agent, skill deployment (§2).
2. **Which limits v0.12 counts:** five: steps, tool calls, wall time, tokens and cost; turns folded into steps; tokens and cost checked before each call on a worst case (§1).
3. **What happens when a limit stops a run:** hand to a human through the kill switch's path with a typed reason; fail honest where no human is behind the ask (§4).
4. **Loop detection:** nudge, then stop: the second identical call returns the earlier result marked as a repeat; the third stops the run with `loop_detected` (§3).
5. **Who sets the platform defaults:** the existing platform model admin role (ADR-0150), widened to the default run limits only (§2).

## Consequences

- Every tool added later (retrieve, MCP tools) is bounded from its first day, with no work of its own.
- A runaway run costs at most its cost limit, well before any monthly budget is reached; ADR-0184 still guards the month.
- Owners and collective admins get settings they must understand; defaults are chosen so most never touch them.
- A worst-case pre-call estimate can stop a run one call early; that is the price of never overshooting.
- A platform model admin's reach now goes beyond the LLM catalogue: they also set the default run limits for every collective. ADR-0150 is amended to say so.
- A run may hold a connection for up to the gateway's 2-minute bound; callers with their own shorter timeouts may need theirs raised to match.

## Rejected

- **A cost limit checked only after each call.** Simpler, but overshoots by up to one call's worst case, which a cost limit exists to prevent.
- **Enforcing run limits in the provider adapters.** The adapters see one call, not a run.
- **Folding run limits into budget caps (ADR-0184).** Budgets are monthly and per tenant, read from an asynchronous ledger; run limits are synchronous and per answer. They share the price book, not the mechanism.
