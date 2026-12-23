# Tutorial 6: Capability Probes (PRD FR20)

A capability probe asks an agent "can you handle this?" without actually invoking it. The Concierge fans probes out across every (or selected) agent in parallel, ranks them by reported confidence, and returns the slate — so a caller knows where to spend a full `interact` call.

The automated twin is [`tests/e2e/06-capability-probes.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/06-capability-probes.sh).

## Setup

Same stack as before, plus two tokens:

```bash
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## How probes work at the protocol level

A probe is just an `interact` call with `engagement_level: "probe"`. The gateway:

1. Authenticates the caller (same JWT validation)
2. Resolves the ACL via the registry (same path)
3. Calls a **probe handler** instead of the full agent — fast, returns `{can_handle, confidence, reason}`
4. Emits an outbox event tagged `engagement_level: probe` (so the meter can break out probe vs assistant volumes later)
5. Returns the structured probe response

Concierge `POST /v1/concierge/probe` orchestrates the fan-out over every candidate.

## T6.2: Probe across all agents ([Kai](./README.md#personas), joke-shaped query)

```bash
curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"tell me a joke about programming"}' \
  | python3 -m json.tool
```

Expected (ranked by `result.confidence`, allowed first):

```json
{
  "query": "tell me a joke about programming",
  "caller": "00000000-0000-0000-0000-000000000001",
  "candidates": [
    {
      "agent": { "name": "tell-me-a-joke", ... },
      "http_status": 200,
      "status": "ok",
      "engagement_level": "probe",
      "result": {
        "can_handle": true,
        "confidence": 0.9,
        "reason": "specialises in programmer-flavoured jokes"
      }
    },
    {
      "agent": { "name": "tell-me-a-secret", ... },
      "http_status": 200,
      "status": "ok",
      "result": {
        "can_handle": false,
        "confidence": 0.2,
        "reason": "not specialised for this topic"
      }
    }
  ]
}
```

The joke agent's probe handler matches on the keyword "joke" and returns high confidence; the secret agent has no keyword match and reports low confidence with `can_handle: false`. T6.2 / T6.3 / T6.4 / T6.5 / T6.6 each assert one slice of this response.

## T6.7–T6.9: Denial propagates as data

```bash
curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"any hidden history?"}' \
  | python3 -m json.tool
```

[Sam](./README.md#personas) can't access `tell-me-a-secret` — but the probe doesn't surface that as an error. The denial flows through as a structured candidate with `http_status: 403` and `reason: "open deny"`:

```json
{
  "candidates": [
    {
      "agent": { "name": "tell-me-a-joke", ... },
      "http_status": 200,
      "result": { "can_handle": true, "confidence": 0.3, ... }
    },
    {
      "agent": { "name": "tell-me-a-secret", ... },
      "http_status": 403,
      "status": "denied",
      "reason": "open deny",
      "agent_name": "tell-me-a-secret"
    }
  ]
}
```

A calling agent reads `http_status` and decides what to do — sometimes denied is informative ("I now know there's an agent here I can't reach"), sometimes it's quietly skipped. The platform doesn't decide for the caller.

The ranking puts allowed candidates first, denied ones last (T6.9).

## T6.10: Narrowing the fan-out with `agent_ids`

You don't have to probe everything. Passing explicit `agent_ids` restricts the fan-out:

```bash
curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"query\":\"anything\",\"agent_ids\":[\"10000000-0000-0000-0000-000000000001\"]}" \
  | python3 -m json.tool
```

Expected: exactly one candidate (`tell-me-a-joke`).

## T6.11–T6.12: Probes are observable in the event stream

Every probe through the gateway lands in `interactions` with `engagement_level = 'probe'`. Confirm by sending a probe via the gateway directly and querying:

```bash
curl -s -X POST http://localhost:7100/v1/interactions \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","engagement_level":"probe","payload":{"query":"joke"}}' \
  | python3 -m json.tool

sleep 2

docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT engagement_level, status FROM interactions
  WHERE engagement_level = 'probe'
  ORDER BY recorded_at DESC LIMIT 1;"
```

Expected:
```
 engagement_level | status 
------------------+--------
 probe            | ok
```

The logger drained an `engagement_level: probe` row into the `interactions` table. The meter aggregates it under its `status` (here `ok`) — distinct from full assistant invocations.

## T6.13: The recommended probe-then-interact pattern

This is how an agent driving Collective should use the platform:

```bash
# Step 1: probe to find the best candidate
PROBE=$(curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"query":"joke"}')

# Step 2: take the top-ranked agent's ID
BEST=$(echo "$PROBE" | python3 -c "import json,sys; print(json.load(sys.stdin)['candidates'][0]['agent']['agent_id'])")

# Step 3: broker a full interaction with that one
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$BEST\"}" \
  | python3 -m json.tool
```

Expected: the joke. End-to-end: probe → rank → interact → response, all via Concierge.

The MCP adapter exposes both stages: `probe` and `interact`. An LLM driving the tools through Claude Code or TermQ can use this exact pattern.

## What you learned

- The engagement spectrum is structural, not narrative — `probe` is a different invocation mode that returns a different shape from the same agent
- Probes are cheap (canned signal, no full LLM call), so it's safe to fan them out
- The Concierge's `/v1/concierge/probe` is the orchestration surface; the gateway's `engagement_level: probe` is the per-agent primitive
- ACL denials flow through as structured data, not errors — the caller decides whether to surface or skip them
- Every probe is in the event stream, tagged `engagement_level: probe`, so the meter can report on probe-vs-assistant ratios as a measure of Concierge efficiency

## What's NOT here yet

- The meter currently aggregates by `(caller, agent, day, status)` only — to break out probe-vs-assistant volumes we'd add `engagement_level` to the aggregate key
- Phase 1 probe handlers are keyword-based heuristics. Real agents will run LLM-driven probes ("given this query, can you handle it?") as part of the Workspace runtime
- The Concierge doesn't currently *use* probes itself (the `/v1/concierge/broker` flow goes straight to the gateway). Wiring an LLM-driven Concierge that probes first → picks → brokers is Phase 2/3 work

## Next

(More tutorials land as features do — Partner Workspace lifecycle, channel adapters beyond MCP, …)
