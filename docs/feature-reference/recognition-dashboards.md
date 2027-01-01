# Tutorial 28: Recognition & dashboards (PRD FR52, FR73)

The metering pipeline ([Tutorial 03](./observability.md), [17](./billing-reports.md)) already turns every interaction into an aggregate. This tutorial reads that same data two new ways — **analytics** ("how are my agents being used?") and **recognition** ("what standing have I earned?") — without adding any new tracking. Both are byproducts of data the platform already holds.

The automated twin is [`tests/e2e/28-recognition-dashboards.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/28-recognition-dashboards.sh).

## The two halves

| | FR73 — Analytics | FR52 — Recognition |
|---|---|---|
| Question | How are agents used? | What has a Partner earned? |
| Scope | Per agent: your own and collective-owned; admins see all | Per Partner (the caller) |
| Source | `usage_aggregates` (meter) | published agents (registry) + questions/reviews/onboarding (gateway) + interactions served (meter) |
| Surface | `/analytics` page · `collective analytics` | `/recognition` page · `collective recognition` |

## FR73: per-agent analytics

The meter's `usage_aggregates` projection now carries **`engagement_level`** in its key (and a denormalised **`owner_partner`**) — see [ADR-0040](../architecture/adr/0040-usage-aggregate-engagement-level-and-per-agent-analytics.md). That one schema change is what lets a read endpoint answer "how often does this agent escalate?" without re-querying the raw event stream.

```
interactions ──project──▶ usage_aggregates (now keyed incl. engagement_level)
                                   │
                                   ▼
                    meter GET /v1/analytics/agents
                       │                       │
              web GET /analytics        collective analytics
```

The read returns only what the caller may see ([ADR-0040](../architecture/adr/0040-usage-aggregate-engagement-level-and-per-agent-analytics.md)): an admin gets every agent in the collective, and a member gets the agents they own and collective-owned agents.

Each agent row reports:

- **volume** — total interactions;
- **status mix** — `ok` / `error` / `denied:*` / …;
- **engagement mix** — `assistant` / `review` / `consultancy` / …;
- **escalation rate** — `(review + consultancy) / total`. This is the headline number: how often automated assistant guidance gave way to human attention.

### What's deliberately *not* here

- **Response-time percentiles.** Latency (`duration_ms`) isn't persisted on `interactions` today; surfacing it needs a write-path change through gateway → logger → meter. Staged as its own slice (ADR-0040), not faked here.
- **Per-agent "common topics."** `demand_signals` is collective-wide and has no `agent_id` — topic attribution needs probe-candidate instrumentation, which belongs to the demand/Concierge domain.

## FR52: recognition badges

Recognition is, in the PRD's words, *"a byproduct of existing metering data, not a standalone feature."* So every badge is computed from a signal that **already exists**; signals with no data source yet are shown as **"not yet tracked"** rather than invented. The framework lights them up automatically as their data lands — the catalogue and its data-gates live in [ADR-0041](../architecture/adr/0041-recognition-badge-framework.md).

```
registry  marketplace.json   ─┐
gateway   /v1/me/recognition ─┼─▶ web /recognition  (composes badges)
meter     /v1/usage?group_by=owner ─┘   collective recognition (gateway signals only)
```

| Category | Badge | Source | State today |
|---|---|---|---|
| Capability | Published agents | registry `marketplace.json` | **tracked** (Bronze 1 / Silver 3 / Gold 10) |
| Capability | Multi-domain skills | — | not yet tracked (needs a domain tag on agents) |
| Community | Questions answered | gateway (`questions.status='answered'`) | **tracked** (1 / 5 / 25) |
| Community | Review participant | gateway (`review_threads`) | **tracked** (1 / 5 / 15) |
| Community | Most helpful / mentor | — | not yet tracked (no helpfulness signal) |
| Builder | Contributed templates & guides | — | not yet tracked (no artifact tracking) |
| Milestone | overall progression | gateway onboarding level 0–3 | **tracked** |

The gateway's `GET /v1/me/recognition` is caller-scoped from the JWT — you can't read (or fabricate) another Partner's standing. The CLI reaches it through the Concierge proxy (the same Postgres-free posture as the rest of the Partner read surface); the web hits the gateway directly.

## Setup

```bash
GATEWAY_URL=http://localhost:7100
REGISTRY_URL=http://localhost:7101
CONCIERGE_URL=http://localhost:7200
METER_URL=http://localhost:7300
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
KAI_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=kai&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

This chapter uses Kai's own copy of the joke agent, which you find by name. The seeded `tell-me-a-joke` template belongs to the collective, so every member sees it. The second command lets Sam call Kai's copy:

```bash
JOKE_ID=$(curl -s "$REGISTRY_URL/v1/workspaces/kai/agents?collective_id=c0" -H "Authorization: Bearer $KAI_TOKEN" \
  | python3 -c "import json,sys; print(next(a['agent_id'] for a in json.load(sys.stdin)['agents'] if a['name']=='tell-me-a-joke'))")
curl -s -X PUT "$REGISTRY_URL/v1/agents/$JOKE_ID/acls" -H "Authorization: Bearer $KAI_TOKEN" \
  -H "Content-Type: application/json" -d '{"acls":[{"subject":"open","level":"full"}]}'
```

## T28.1–T28.2: Generate an interaction profile

Sam makes one **assistant** call to Kai's joke agent, then opens a **review** thread on it. That's one non-escalating interaction and one escalation — exactly what makes the escalation rate non-zero.

```bash
curl -s -X POST "$GATEWAY_URL/v1/interactions" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"assistant\",\"payload\":{\"text\":\"tell me a joke\"}}"
curl -s -X POST "$GATEWAY_URL/v1/interactions" -H "Authorization: Bearer $SAM_TOKEN" \
  -H "Content-Type: application/json" \
  -d "{\"agent_id\":\"$JOKE_ID\",\"engagement_level\":\"review\",\"payload\":{\"topic\":\"T27\",\"text\":\"opening turn\"}}"
```

## T28.3–T28.6: Read the analytics

After the meter's projection tick, Kai (the joke agent's owner, and an admin) reads the analytics. Sam, who only called the agent, does not get it here. The joke agent appears with both engagement tiers and a non-zero escalation rate:

```bash
curl -s "$METER_URL/v1/analytics/agents" -H "Authorization: Bearer $KAI_TOKEN" | python3 -m json.tool
```

```jsonc
{
  "agents": [
    {
      "agent_id": "<the id in JOKE_ID>",
      "agent_name": "tell-me-a-joke",
      "total": 2,
      "by_status": { "ok": 1, "opened": 1 },
      "by_engagement": { "assistant": 1, "review": 1 },
      "escalations": 1,
      "escalation_rate": 0.5
    }
  ]
}
```

## T28.6b–T28.6c: Read as a member who does not own the agent

Sam called Kai's agent but does not own it, so Kai's agent is not in Sam's analytics. In usage, Sam gets only Sam's own calls to it:

```bash
curl -s "$METER_URL/v1/analytics/agents" -H "Authorization: Bearer $SAM_TOKEN" | python3 -m json.tool
curl -s "$METER_URL/v1/usage?agent=$JOKE_ID" -H "Authorization: Bearer $SAM_TOKEN" | python3 -m json.tool
```

## T28.7–T28.9: Read the recognition signals

Kai — the agent owner and the review's target — reads their own signals:

```bash
curl -s "$CONCIERGE_URL/v1/me/recognition" -H "Authorization: Bearer $KAI_TOKEN" | python3 -m json.tool
```

```jsonc
{
  "onboarding_level": 2,
  "answered_questions": 0,
  "reviews_participated": 1,
  "reviews_resolved": 0
}
```

On a new stack, `onboarding_level` is 2: Kai has a workspace and an agent. It is 3 after Kai publishes an agent.

## T28.10–T28.11: The tenant boundary

Both reads validate the forwarded JWT locally and fail closed ([ADR-0031](../architecture/adr/0031-service-trust-boundary-and-auth-model.md)). An unauthenticated call to either is rejected with `401` — there is no `?collective_id=` back door.

## From the CLI

```bash
collective analytics                       # per-agent analytics (FR73)
collective analytics -since 2026-01-01     # bounded to a window
collective recognition                     # your recognition signals (FR52)
```

## In the web UI

Collective admin analytics: per-agent interactions and escalation rate.

![Collective admin analytics: per-agent interactions and escalation rate](images/recognition-dashboards-admin-analytics.png)

Recognition tab with milestone, capability and community badges.

![Recognition tab with milestone, capability and community badges](images/recognition-dashboards-me-recognition.png)

Under **Insights**: **Analytics** (`/analytics`) renders the per-agent table with a totals strip and escalation rate; **Recognition** (`/recognition`) shows your milestone and badge cards, with untracked badges greyed as "not yet tracked."

## What you learned

- Both features are **byproducts** of existing data — the only schema change is adding `engagement_level` + `owner_partner` to the meter's projection (ADR-0040).
- **Escalation rate** is the analytics headline: how often `assistant` guidance escalates to `review`/`consultancy`.
- Recognition refuses to **invent tracking** — ungrounded badges read "not yet tracked" and light up when their data arrives (ADR-0041).
- Identity-from-token keeps recognition private and keeps analytics tenant-scoped.

## What's NOT here yet

- **Latency percentiles** and **per-agent topics** for FR73 (ADR-0040) — each needs a foundation (a metered `duration_ms`; probe-candidate attribution).
- **Multi-domain, mentorship, and Builder badges** for FR52 (ADR-0041) — waiting on agent domain tags, a helpfulness signal, and contributed-artifact tracking respectively.
