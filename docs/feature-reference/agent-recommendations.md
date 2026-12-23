# Tutorial 26: Agent recommendations (PRD FR25, part 2)

[Tutorial 24](./agent-suggestions.md) turned your recurring unmet demand into "build or recruit" prompts. But sometimes the collective *already* has an agent that fits — one that didn't exist (or you never tried) when you first searched. This tutorial closes that loop: when an existing agent now matches a recurring pattern, your suggestions point you at it instead.

The automated twin is [`tests/e2e/26-agent-recommendations.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/26-agent-recommendations.sh).

## How it decides

For each recurring pattern in your `/v1/suggestions`, the gateway looks for **existing agents** whose name or description matches the pattern (keyword substring, same matching the registry's discovery uses) — and that **you haven't interacted with** ("under-used"). If any match:

- they're listed in `matching_agents`,
- the `action` flips from `build_or_request` to **`try_agent`**,
- the prompt becomes "*N agent(s) you haven't used now match it — try X*".

If nothing matches, you get the familiar build/recruit nudge from Tutorial 24. It's still advisory — the platform never invokes anything for you.

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## T26.1–T26.4: A recurring pattern that an existing agent covers

The seed `tell-me-a-joke` agent is described "Returns a programming joke." Seed a recurring pattern for Sam that matches it (and make Sam "unused" for it):

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  DELETE FROM interactions WHERE caller_partner='00000000-0000-0000-0000-000000000003' AND agent_id='10000000-0000-0000-0000-000000000001';
  INSERT INTO demand_signals (collective_id, outbox_id, caller_partner, query_text, signal_type, occurred_at)
  VALUES
    ('0c000000-0000-0000-0000-000000000000', gen_random_uuid(), '00000000-0000-0000-0000-000000000003', 'programming joke', 'probe-all-declined', now()),
    ('0c000000-0000-0000-0000-000000000000', gen_random_uuid(), '00000000-0000-0000-0000-000000000003', 'programming joke', 'probe-all-declined', now());"

curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/suggestions | python3 -m json.tool
```

Expected — the suggestion recommends the existing agent:

```json
{
  "pattern": "programming joke",
  "occurrences": 2,
  "prompt": "You've looked for \"programming joke\" 2 times. 1 agent(s) you haven't used now match it — try tell-me-a-joke.",
  "action": "try_agent",
  "matching_agents": [
    { "agent_id": "…", "name": "tell-me-a-joke", "description": "Returns a programming joke." }
  ]
}
```

## In the web UI

Looking for tab of your own page.

![Looking for tab of your own page](images/agent-recommendations-me-looking-for.png)

`/suggestions` renders matching agents as a list with a **Browse agents** button (instead of "Build an agent") when an existing agent fits.

## What you learned

- FR25 has two sides: when the collective *can't* serve a recurring need it nudges build/recruit; when it *now can*, it recommends the agent.
- "Under-used" = the caller hasn't interacted with the agent — so you're only pointed at things you haven't already tried.
- Matching is keyword-substring (same as discovery), so recommendations are explainable, not a black box.

## What's NOT here yet

- **Semantic matching** — near-synonyms ("legal help" ≈ a "legal-advice" agent) aren't matched yet (keyword only); same clustering refinement tracked in [ADR-0034](../architecture/adr/0034-demand-signals-for-concierge-gap-awareness.md).
- **Ranking** matched agents by relevance/usage — today they're name-ordered.

## Next

This completes the Concierge gap-awareness arc (tutorials 21 → 23 → 24 → 25 → 26): demand becomes observable, a collective report, a personal prompt, a bounded-lifetime record, and finally a pointer to the agent that fills the gap.
