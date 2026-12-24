# Tutorial 24: Agent suggestions (PRD FR25)

[Tutorial 23](./gap-reports.md) showed the **collective-wide** gap report — what *everyone* keeps asking for. This tutorial is the **personal, opt-in** side of the same data: prompts derived from *your own* recurring unmatched requests. "You've looked for this several times and we couldn't help — here's what you could do about it."

The defining constraint from FR25: these are **optional prompts, not automatic actions**. The platform never builds an agent or recruits anyone on its own. You pull the suggestions when you want them; acting on one is always your choice.

The automated twin is [`tests/e2e/24-agent-suggestions.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/24-agent-suggestions.sh).

## How it differs from the gap report

| | Gap report (FR24) | Suggestions (FR25) |
|---|---|---|
| Scope | Collective-wide | Just **you** (the caller) |
| Source | All `demand_signals` | **Your own** `demand_signals` |
| Threshold | Every gap | Only **recurring** ones (`min`, default 2) |
| Framing | A report | Advisory **prompts** with a next action |

A single unmatched search isn't a pattern worth nudging about — so suggestions only surface a query you've hit at least `min` times.

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## T24.1: Build up a recurring pattern

Hit the same unmet need a few times — twice via discovery, once via a probe an agent declines:

```bash
Q="marine survey logistics"
for i in 1 2; do
  curl -s -H "Authorization: Bearer $SAM_TOKEN" \
    "http://localhost:7200/v1/concierge/discover?q=$(python3 -c 'import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))' "$Q")" >/dev/null
done
curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"query\":\"$Q\",\"agent_ids\":[\"10000000-0000-0000-0000-000000000002\"]}" >/dev/null
```

## T24.2–T24.5: Read your suggestions

```bash
sleep 2
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/suggestions | python3 -m json.tool
```

Expected — the recurring pattern becomes an advisory prompt:

```json
{
  "caller": "00000000-0000-0000-0000-000000000003",
  "min_occurrences": 2,
  "suggestions": [
    {
      "pattern": "marine survey logistics",
      "occurrences": 3,
      "probe_all_declined": 1,
      "discover_empty": 2,
      "prompt": "You've looked for \"marine survey logistics\" 3 times and no agent could handle it. You could build an agent for this in your workspace, or register interest so the collective can recruit someone.",
      "action": "build_or_request",
      "last_seen": "…"
    }
  ]
}
```

The `prompt` is the human-facing nudge; `action` is a machine hint the CLI/UI can turn into a button. Because an agent was actually probed and declined (`probe_all_declined > 0`), the prompt uses the firmer "no agent could handle it" wording.

## T24.6–T24.8: The guardrails

- **One-offs don't nag.** A need you searched for only once stays below the recurrence floor (`min`, default 2) and doesn't appear.
- **You can raise the bar.** `?min=99` returns only patterns seen ≥ 99 times — here, nothing.
- **It's private.** Suggestions are per-Partner: another Partner's `/v1/suggestions` never shows your patterns. Identity comes from the token, not a parameter.

```bash
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7200/v1/suggestions?min=99" | python3 -m json.tool
```

## From the CLI

```bash
collective suggestions               # your recurring-demand prompts
collective suggestions -min 3        # only patterns seen ≥ 3 times
```

## In the web UI

Looking for tab of your own page.

![Looking for tab of your own page](images/agent-suggestions-me-looking-for.png)

`/suggestions` ("Suggestions for you", under **Insights**) lists each prompt as a card with a **Build an agent for this** button that drops you into the agent builder — the optional action, one click away, never taken for you.

## What you learned

- FR25 reuses the FR24 substrate but **scopes to the caller** and **filters to recurring** patterns — same data, a personal lens.
- The contract is **advisory**: a pull-only endpoint, prose prompts, an action *hint* — the platform proposes, the Partner disposes.
- Identity-from-token keeps it private: you can't see (or fabricate) anyone else's suggestions.

## What's NOT here yet

- **Semantic clustering** of near-synonym patterns — tracked in [ADR-0034](../architecture/adr/0034-demand-signals-for-concierge-gap-awareness.md). (Keyword-match recommendations of existing agents, and at-write PII masking, *are* now done — see below.)

## Next

[Tutorial 26 — Agent recommendations](./agent-recommendations.md) extends these prompts to point at *existing* agents that now match your pattern. The full arc: demand observable (21) → collective report (23) → personal prompt (24) → bounded retention (25) → recommend an existing agent (26).
