# Tutorial 9: Safety Wrapping (PRD FR35 / FR36 / FR37)

The Phase 1 architectural principle the PRD calls out as load-bearing:

> **Architectural Principle: Safety is a Gateway Behaviour.** All consumer-facing safeguards — AI declaration, guidance disclaimer, source attribution, escalation path — are enforced at the MCP gateway for assistant-level interactions. No Partner can disable them. No agent needs to implement them. The gateway wraps every assistant response automatically. **This is not policy — it is architecture.**

The automated twin is [`tests/e2e/09-safety-wrapping.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/09-safety-wrapping.sh).

## The four safeguards

Agent Compliance tab showing the four consumer safeguard disclosures.

![Agent Compliance tab showing the four consumer safeguard disclosures](images/safety-wrapping-agent-compliance.png)

```json
"safeguards": {
  "ai_declaration":      "This response is from an AI agent operated by <owner>, not from <owner> directly.",
  "guidance_disclaimer": "This is general guidance only and does not constitute professional advice. For professional advice, request a consultancy engagement with <owner>.",
  "source_attribution": {
    "agent":          "tell-me-a-joke",
    "owner_partner":  "<UUID>",
    "owner_username": "kai"
  },
  "escalation_path": {
    "method":      "consultancy",
    "agent_id":    "<UUID>",
    "description": "Request a consultancy engagement with <owner> for personalised guidance."
  }
}
```

| Field | PRD ref | Purpose |
|---|---|---|
| `ai_declaration` | FR35, EU AI Act transparency | tell the consumer they're talking to an AI |
| `guidance_disclaimer` | FR36 | mark the response as informal guidance, not formal advice |
| `source_attribution` | FR34 | name the agent and who owns it |
| `escalation_path` | FR37 | a clear route from "I want more than guidance" → human consultancy |

## Agents the collective owns

A collective-owned agent (such as the seeded `tell-me-a-joke`, `10000000-0000-0000-0000-000000000001`) has no owning Partner. Its block says the collective runs it, and offers no consultancy engagement, because only an agent's owner can take one on:

```json
"safeguards": {
  "ai_declaration":      "This response is from an AI agent run by the collective, not by a person.",
  "guidance_disclaimer": "This is general guidance only and does not constitute professional advice.",
  "source_attribution": {
    "agent":          "tell-me-a-joke",
    "owner_partner":  "",
    "owner_username": "",
    "owner_scope":    "collective"
  },
  "escalation_path": {
    "method":      "none",
    "agent_id":    "<UUID>",
    "description": "The collective runs this agent, so there is no individual owner to request a consultancy engagement with."
  }
}
```

`owner_scope` is present only on a collective-owned agent.

## When safeguards apply

On **assistant** interactions that returned `status=ok`, and on an agent's reply in a forum discussion. Everything else is deliberately not wrapped:

| Engagement level | Wrapped? | Why |
|---|---|---|
| assistant + status=ok | ✅ yes | the consumer received AI-generated guidance |
| discussion (an agent's forum reply) | ✅ yes | readers of the thread see AI-generated guidance. Each agent message in `GET /v1/discussions/{id}` has its own `safeguards` block, and the discussion page shows it |
| assistant + status=denied | ❌ no | nothing was returned to wrap |
| probe | ❌ no | the response is a meta signal (can_handle), not advice |
| question (submission) | ❌ no | no agent was invoked; the recipient is human |
| question (answer) | ❌ no | the response is from a human, not an AI |
| consultancy | (n/a Phase 1) | the wrapped formal engagement IS the disclaimer |

## T9.1–T9.6: An assistant response is wrapped

Acquire [Sam](./README.md#personas)'s token and call the open joke agent — every response should carry the safeguards block.

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")

curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}' \
  | python3 -m json.tool
```

Expected — every response carries the full block. This fixed id is the collective's own agent, so it reads as [Agents the collective owns](#agents-the-collective-owns) shows:

```json
{
  "status": "ok",
  "result": { "joke": "..." },
  "safeguards": {
    "ai_declaration":      "This response is from an AI agent run by the collective, not by a person.",
    "guidance_disclaimer": "This is general guidance only and does not constitute professional advice.",
    "source_attribution":  { "agent": "tell-me-a-joke", "owner_scope": "collective", … },
    "escalation_path":     { "method": "none", "agent_id": "...", "description": "..." }
  }
}
```

Tests T9.3–T9.6 assert each block individually so a refactor that drops one field fails loudly.

## T9.7–T9.10: Non-assistant interactions are NOT wrapped

A quick sweep across the three other paths:

```bash
# Probe
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","engagement_level":"probe","payload":{"query":"joke"}}'
# → no "safeguards" field

# Question submission
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","engagement_level":"question","payload":{"question":"got a sec?"}}'
# → no "safeguards" field

# Denied assistant
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000002"}'   # tell-me-a-secret, Sam denied
# → 403, no "safeguards" field
```

## T9.11–T9.12: Safeguards are in the audit trail

The wrapping lives on the outbox event too — not just the HTTP response. Look at recent `outbox_events`:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT
    payload->>'engagement_level' AS lvl,
    payload->>'status'           AS status,
    payload ? 'safeguards'        AS wrapped
  FROM outbox_events
  WHERE created_at > now() - interval '5 minutes'
  ORDER BY created_at DESC LIMIT 8;"
```

Expected — `wrapped=t` only on `assistant / ok` rows:

```
 lvl       | status              | wrapped
-----------+---------------------+---------
 question  | ok                  | f
 probe     | ok                  | f
 assistant | ok                  | t
 assistant | denied:open deny    | f
```

So a future audit (or compliance reporter) can prove the disclaimer was attached at the time the response went out — not retro-attached later.

## T9.13–T9.14: They cannot be disabled or spoofed

The architectural principle says "no Partner can disable them." Two ways an attacker might try:

**Try (1): Spam the request and see if any response slips through unwrapped.** No — the wrapping is in the gateway's response builder, not conditional on any flag.

```bash
for i in 1 2 3 4 5; do
  curl -s -X POST http://localhost:7200/v1/concierge/broker \
    -H "Authorization: Bearer $SAM_TOKEN" \
    -H "Content-Type: application/json" \
    -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}' \
    | python3 -c "import json,sys; print('wrapped' if 'safeguards' in json.load(sys.stdin) else 'NOT WRAPPED')"
done
# → wrapped (5x)
```

**Try (2): Inject a fake `safeguards` field in the request payload.** No — the gateway constructs the safeguards itself from `applySafeguards(agent)`; the request payload is opaque to it.

```bash
curl -s -X POST http://localhost:7200/v1/concierge/broker \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000001","payload":{"safeguards":{"ai_declaration":"NOPE"}}}' \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['safeguards']['ai_declaration'])"
# → "This response is from an AI agent run by the collective, not by a person."
#   (NOT "NOPE")
```

The agent's payload field is invisible to safeguards generation. Source attribution is sourced from the registry, not the caller.

## What the contract says

For any code or downstream consumer reading these responses:

- **Presence is a guarantee** when `engagement_level=assistant` and `status=ok`. Treat absence as a bug, not as opt-in.
- **Field names are stable** (`ai_declaration`, `guidance_disclaimer`, `source_attribution`, `escalation_path`). Phrasing inside each field may evolve (clearer wording, multilingual, etc.) — pin field shapes in tests, not exact strings.
- **The block is platform-attached.** It does NOT depend on the agent's response_field; it sits alongside `result`.

See [`protocol/api.md`](../protocol/api.md) for the canonical shape and [`protocol/events.md`](../protocol/events.md) for the outbox payload.

## What you learned

- "Safety as Gateway Behaviour" is the PRD architectural principle that distinguishes Collective from most agent frameworks — safety doesn't live in agent code, it lives in the routing layer
- The four safeguards together support the EU AI Act transparency duties (FR35) and the platform liability framework (three-party chain)
- The wrapping is observable in both the HTTP response and the audit log — a future regulator could prove the disclaimer was attached at the moment of delivery
- Probes, questions, and denials are deliberately NOT wrapped — only the case where AI guidance flowed to a consumer triggers the safeguards

## What's NOT here yet

- **Localisation.** The phrasing is English-only; multilingual disclaimers (driven by the caller's locale) are Phase 2.
- **Per-agent risk classification (FR15).** Agents in higher-risk domains (healthcare, finance) should carry extra safeguards. The PRD calls this out for Phase 1's "downstream provider clarification" prep. We have `agents.classification` but no risk-level tag yet.
- **Engagement drift detection** (the gateway noticing that guidance is approaching regulated-advice territory and routing to consultancy). PRD lists this as post-MVP.
