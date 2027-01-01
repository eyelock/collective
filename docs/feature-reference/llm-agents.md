# Tutorial 10: LLM-Driven Agents

The PRD's Phase 1 exit signal is *"Tech Partners are building real agents on the platform, not just test scaffolding."* This tutorial closes that gap. With an Anthropic API key configured, the gateway calls a real model whenever an agent has a `system_prompt`. Without one, it falls back to the canned Phase 1 responses — so the platform stays functional in CI and on dev machines that don't want to spend tokens.

The automated twin is [`tests/e2e/10-llm-agents.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/10-llm-agents.sh). It runs against whichever path is configured.

## How it works

Agent Setup tab: description, system prompt, model, visibility, scheduling front desk and runtime settings.

![Agent Setup tab: description, system prompt, model, visibility, scheduling front desk and runtime settings](images/llm-agents-runtime.png)

When the gateway receives an assistant interaction:

```
                       gateway.invokeAgent
                              │
              ┌───────────────┴───────────────┐
              │                               │
      llm.Available()             llm not available OR
        AND agent has              agent has no system_prompt
       a system_prompt                   │
              │                          ▼
              ▼                  ┌─────────────────┐
   ┌──────────────────┐          │ canned switch   │
   │ LLM Messages API │          │ (Phase 1 seed)  │
   │  → response text │          └─────────────────┘
   │  → token usage   │                  │
   └────────┬─────────┘                  │
            │                            │
            ▼                            ▼
       wrap response under agent.response_field
            │
            ▼
       safeguards block (always; FR35/36/37)
            │
            ▼
       outbox + HTTP response
```

The wrapping under `response_field` means clients keep seeing `result.joke` whether the joke was canned or generated. New for LLM mode: `result.model` and `result.tokens.{input,output,total}` so the meter can later attribute cost.

If the LLM call fails (network, rate limit, etc.), the gateway falls back to canned. No 500s to consumers because of a transient model outage.

## Enabling the LLM path

Set the key in the shell where the gateway runs, then restart it.

**If you're running `make dev` / mprocs:** add the exports to your `.envrc` (or shell rc) *before* launching `make dev` so mprocs inherits them. Then restart the `gateway` pane inside mprocs (move to it and press `r`).

**If you're running services by hand:**

```bash
export ANTHROPIC_API_KEY="sk-ant-…"
export ANTHROPIC_MODEL="claude-haiku-4-5"   # optional, defaults to haiku-4-5

# Only do this if you started the gateway in this shell — do NOT run under mprocs,
# it will kill the mprocs-supervised process and leave the supervisor confused.
PID=$(lsof -nP -iTCP:7100 -sTCP:LISTEN -t)
[ -n "$PID" ] && kill -9 $PID
(cd services/gateway && go run . &)
```

The gateway logs `"llm client ready", "available": true` at boot. If you see `"available": false`, you didn't export the key in the same shell.

## T10.1–T10.3: The registry's agent record

The agent's LLM behaviour comes from two columns on the `agents` table:

| Column | Used by | Phase 1 seed value |
|---|---|---|
| `system_prompt` | LLM call's system prompt | "You are a programming joke generator…" (joke), "…keeper of the Collective's lore…" (secret) |
| `response_field` | JSON key the gateway wraps the reply under | `joke`, `secret` |

The registry exposes both in `/v1/agents/{id}/access`. Verify:

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
# Kai's own copy of tell-me-a-joke. The collective owns the seeded template.
JOKE_ID=$(curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/workspaces/kai/agents?collective_id=c0" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
curl -s -H "Authorization: Bearer $KAI_TOKEN" \
  "http://localhost:7101/v1/agents/$JOKE_ID/access" | python3 -m json.tool
```

Expected — the `agent` block includes `system_prompt` and `response_field`. `system_prompt` is there because Kai can edit this agent; a member who can only ask it does not get it.

## T10.4–T10.7 (canned path)

When `ANTHROPIC_API_KEY` is unset, every assistant call uses the canned switch:

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
curl -s -X POST http://localhost:7100/v1/interactions \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","payload":{"query":"make me laugh"}}' \
  | python3 -m json.tool
```

Expected:
```json
{
  "status": "ok",
  "result": { "joke": "Why do programmers prefer dark mode? …" },
  "safeguards": { … }   ← still wrapped (Tutorial 9 contract)
}
```

Note: **no `model` or `tokens` field** in the canned result. That absence is the signal that you're on the fallback path.

## T10.4–T10.8 (LLM path)

With the key set, the same call goes to Anthropic:

```json
{
  "status": "ok",
  "result": {
    "joke": "Why did the developer go broke? Because they used up all their cache.",
    "model": "claude-haiku-4-5",
    "tokens": {
      "input_tokens": 38,
      "output_tokens": 22,
      "total_tokens": 60
    }
  },
  "safeguards": { … }
}
```

The model identifier and token usage flow through to the outbox event too — so the meter can roll up tokens per Partner per agent per day (Phase 2 schema extension).

## T10.9–T10.10: Probes are unaffected

Probes don't go through the LLM (they're meant to be cheap meta-signals — Tutorial 6 covers the rationale). The keyword-matched probe handler runs regardless of API key configuration. No `tokens` field on probe responses.

## What you learned

- Phase 1 closes its exit signal: agents are real now when configured with an API key
- The fallback story keeps CI and dev environments deterministic — and resilient to transient model outages
- `response_field` is the indirection that lets clients keep their existing field names (`joke`, `secret`) regardless of source
- Tokens flow through the audit trail, ready for billing

## What's NOT here yet

- **Per-Partner API keys** (PRD FR62: "Partner specifies a preferred model"). Phase 1 is platform-level — one key, one model.
- **Meter aggregation by tokens.** The data is in `interactions.response_payload.tokens`; the meter doesn't yet roll it up. Phase 2: add columns to `usage_aggregates` for input/output/total tokens.
- **Model selection per agent.** All agents use `ANTHROPIC_MODEL` (default `claude-haiku-4-5`). Per-agent override is a column away.
- **Streaming responses.** Single round-trip today. SSE-style partial deltas for long responses is Phase 2/3.
- **Probes via LLM.** Probes stay keyword-matched. PRD calls this out — probes should be cheap; LLM probes are an expensive optimisation that lands later.

## Phase 1 status — done

The Phase 1 must-haves (see [`docs/architecture/overview.md`](../architecture/overview.md)):

| Phase 1 must-have | State |
|---|---|
| Authentication & identity | ✅ |
| MCP permission gateway | ✅ (HTTP/JSON; MCP protocol is the adapter's job) |
| Agent registry | ✅ |
| Concierge with probe | ✅ (Tutorial 6) |
| Event stream tagged with engagement spectrum | ✅ |
| Interaction consumers | ✅ (logger + meter + notifier) |
| Multi-collective architecture | ✅ tenant isolation proven in code (ADR-0014, `tests/e2e/W0-tenant-and-rbac.sh`); `collective_id` scopes every query. Deploying a *second* collective is Phase 3. |
| Consumer-facing safeguards at the gateway | ✅ (Tutorial 9) |
| Terminal-first UX | ✅ (CLI + MCP) |
| **Real agents (Phase 1 exit signal)** | ✅ **(this tutorial — set the env var)** |

The Phase 1 walking skeleton is operational. The next moves it pointed to — onboarding, workspace lifecycle, real channel adapters, the multi-collective tenant seam — have since shipped (Tutorials 11, 18, 19, and the Wave 0 RBAC/tenant work). Remaining polish: meter token aggregation, model selection per agent, streaming responses.
