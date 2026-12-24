# Tutorial 23: Capability gap reports (PRD FR24)

[Tutorial 21](./demand-signals.md) captured *unmatched demand* — every time a discovery or probe found no agent that could help, a row landed in `demand_signals`. This tutorial reads those rows back as a **capability gap report**: "what does the collective keep being asked for that it can't yet serve?"

The automated twin is [`tests/e2e/23-gap-reports.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/23-gap-reports.sh).

## What the report is

A ranked, collective-wide aggregation of `demand_signals`:

- **grouped** by a normalized query (lowercased, whitespace-collapsed), so "Legal advice" and " legal advice " cluster together;
- **split** by signal strength — `probe_all_declined` (strong: no agent could handle it) vs `discover_empty` (weak: nothing matched the keywords);
- **ranked** by a weighted `score = 2·probe_all_declined + discover_empty`, so genuine "no one can do this" gaps surface above keyword misses.

It's **collective-level** — there's no operator role yet, so every authenticated Partner sees the same report. Gaps are a property of the collective, not of one Partner.

## Where it lives (and why)

```
demand_signals ──aggregate──▶ gateway GET /v1/demand/report
                                       │
                          ┌────────────┴────────────┐
                          ▼                          ▼
                Concierge GET /v1/gaps         web GET /gaps
                (CLI `collective gaps`)        (server-rendered page)
```

The gateway owns the SQL (it has Postgres); the Concierge proxies it (it doesn't), keeping the same Postgres-free posture as the signal-emission path. Same reason the report isn't in the meter — gaps aren't usage.

## Setup

```bash
SAM_TOKEN=$(curl -s -X POST http://localhost:8080/realms/c0/protocol/openid-connect/token \
  -H "Content-Type: application/x-www-form-urlencoded" \
  -d "grant_type=password&client_id=collective-platform&username=sam&password=dev" \
  | python3 -c "import json,sys; print(json.load(sys.stdin)['access_token'])")
```

## T23.1–T23.2: Generate a known gap

Discover an unserved topic twice (two weak signals), then probe an agent that can't help (one strong signal) — all for the **same** query so they cluster:

```bash
Q="antique clock repair advice"
for i in 1 2; do
  curl -s -H "Authorization: Bearer $SAM_TOKEN" \
    "http://localhost:7200/v1/concierge/discover?q=$(python3 -c 'import urllib.parse,sys;print(urllib.parse.quote(sys.argv[1]))' "$Q")" >/dev/null
done

curl -s -X POST http://localhost:7200/v1/concierge/probe \
  -H "Authorization: Bearer $SAM_TOKEN" -H "Content-Type: application/json" \
  -d "{\"query\":\"$Q\",\"agent_ids\":[\"10000000-0000-0000-0000-000000000002\"]}" >/dev/null
```

## T23.3–T23.7: Read the report

```bash
sleep 2   # let the logger drain the signals into demand_signals
curl -s -H "Authorization: Bearer $SAM_TOKEN" http://localhost:7200/v1/gaps | python3 -m json.tool
```

Expected — our query is the top gap, aggregated across both signal types:

```json
{
  "collective_scope": true,
  "distinct_gaps": 1,
  "gaps": [
    {
      "query": "antique clock repair advice",
      "sample_query": "antique clock repair advice",
      "total": 3,
      "probe_all_declined": 1,
      "discover_empty": 2,
      "score": 4,
      "first_seen": "…",
      "last_seen": "…"
    }
  ]
}
```

`total` is 3 (two discover-empty + one probe-all-declined); the split is recorded separately; `score` = 2·1 + 2 = 4.

## T23.8–T23.10: Filters

```bash
# Cap the rows
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7200/v1/gaps?limit=1" | python3 -m json.tool

# Window by date — a future `since` yields an empty report
curl -s -H "Authorization: Bearer $SAM_TOKEN" "http://localhost:7200/v1/gaps?since=2099-01-01" | python3 -m json.tool
```

An invalid `since` (not `YYYY-MM-DD` or RFC3339) returns 400.

## From the CLI

```bash
collective gaps                       # top 20 gaps, collective-wide
collective gaps -since 2026-05-01      # only signals on/after a date
collective gaps -limit 5              # top 5
```

## In the web UI

Discover search with no matches and the Opportunities to fill section.

![Discover search with no matches and the Opportunities to fill section](images/gap-reports-discover-gaps.png)

`/gaps` (under **Insights** in the sidebar) renders the same report as a table — demand, times asked, the strong/weak split, and when it was last seen. A high "strong" count is a candidate to recruit an Associate or build an agent for.

## What you learned

- A gap report is **emergent, not pre-defined** — categories come from real demand patterns, not a fixed taxonomy.
- The **strong/weak split matters**: `probe_all_declined` ("no agent could") is firmer evidence than `discover_empty` ("no keyword match"), and the score weights it accordingly.
- The read path keeps the Concierge **Postgres-free** — the gateway owns the aggregation, the Concierge proxies it, exactly mirroring the write path.

## What's NOT here yet

- **Semantic clustering** — grouping is exact-normalized-query for now; clustering near-synonyms ("legal help" ≈ "legal advice") is a later refinement (ADR-0034).

(Per-Partner suggestions are [Tutorial 24](./agent-suggestions.md); `query_text` is already PII-masked at write (Tutorial 21) and aged out on a retention sweep ([Tutorial 25](./demand-retention.md)).)

## Next

[Tutorial 24 — Agent suggestions](./agent-suggestions.md) (FR25): the per-Partner, opt-in side of gap awareness.
