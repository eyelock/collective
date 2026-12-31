# Tutorial 3: Observability

The event-sourced backbone. Every interaction emits one event to the Postgres outbox, transactionally with the gateway's decision. Two downstream consumers project from that single source:

- **Logger** drains the outbox into the immutable `interactions` table (the audit log)
- **Meter** projects from `interactions` into `usage_aggregates` (per-`(caller, agent, day, status)` counts)

The automated twin is [`tests/e2e/03-observability.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/03-observability.sh).

Costs page, Usage tab with filters, group-by and Download CSV.

![Costs page, Usage tab with filters, group-by and Download CSV](images/observability-costs-usage.png)

Activity tab listing usage by day, agent and status.

![Activity tab listing usage by day, agent and status](images/observability-me-activity.png)

Agent Activity tab showing the usage rollup.

![Agent Activity tab showing the usage rollup](images/observability-agent-activity.png)

## Setup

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

Snapshot the current counts so we can verify exact deltas:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT 'outbox' AS t, count(*) FROM outbox_events
  UNION ALL SELECT 'interactions', count(*) FROM interactions
  UNION ALL SELECT 'usage_aggregates', count(*) FROM usage_aggregates;"
```

## T3.1–T3.4: Trigger three interactions, watch the chain

```bash
# Two allowed + one denied → 3 outbox events, 3 interactions
for _ in 1 2; do
  curl -s -o /dev/null -X POST http://localhost:7200/v1/concierge/broker \
    -H "Content-Type: application/json" \
    -H "Authorization: Bearer $KAI_TOKEN" \
    -d '{"agent_id":"10000000-0000-0000-0000-000000000001"}'
done
curl -s -o /dev/null -X POST http://localhost:7200/v1/concierge/broker \
  -H "Content-Type: application/json" \
  -H "Authorization: Bearer $SAM_TOKEN" \
  -d '{"agent_id":"10000000-0000-0000-0000-000000000002"}'

sleep 2   # let the logger and meter catch up
```

Verify the outbox grew by exactly 3 (T3.1), interactions grew by exactly 3 (T3.2), and nothing's still pending (T3.3):

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT count(*) FROM outbox_events WHERE processed_at IS NULL;"
```

Expected: `0`

Every interaction must carry an `engagement_level` tag (PRD: "engagement spectrum from day one"). T3.4 verifies:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT count(*) FROM interactions WHERE engagement_level IS NULL;"
```

Expected: `0`

## T3.5: The meter's checkpoint advances

The meter polls `interactions` (not the outbox — see the README in [`services/meter/`](https://github.com/eyelock/collective/blob/main/services/meter/README.md)) and tracks where it's read up to:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT consumer, last_recorded_at FROM meter_checkpoint;"
```

The `last_recorded_at` should be at or past the most recent interaction's `recorded_at`. T3.5 asserts the relationship.

## T3.6–T3.7: Usage aggregates incremented

Two [Kai](./README.md#personas)→joke calls, one [Sam](./README.md#personas)→secret denial. The corresponding buckets in `usage_aggregates` should each grow by their respective counts:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT
    (SELECT username FROM partners WHERE id = caller_partner) AS caller,
    (SELECT name     FROM agents   WHERE id = agent_id)       AS agent,
    period_day, status, interaction_count
  FROM usage_aggregates
  ORDER BY period_day DESC, caller, agent, status;"
```

Expected (sample — `interaction_count` continues accumulating across runs):
```
 caller |    agent_name    | period_day |      status      | count 
--------+------------------+------------+------------------+-------
 kai    | tell-me-a-joke   | 2026-05-19 | ok               |     N
 kai    | tell-me-a-secret | 2026-05-19 | ok               |     M
 sam    | tell-me-a-joke   | 2026-05-19 | ok               |     P
 sam    | tell-me-a-secret | 2026-05-19 | denied:open deny |     Q
```

T3.6 asserts `(kai, joke, ok)` grew by 2. T3.7 asserts `(sam, secret, denied:open deny)` grew by 1.

## T3.8–T3.9: Meter HTTP query surface

Read these as Kai, an admin, who sees every agent. A member who is not an admin sees the agents they own, their own calls to other members' agents, and collective-owned agents.

```bash
# Filter by partner
curl -s 'http://localhost:7300/v1/usage?partner=00000000-0000-0000-0000-000000000001&collective_id=c0' | python3 -m json.tool
```

Expected: only Kai's buckets. T3.8 asserts every returned row has `caller_username == "kai"`.

```bash
# Filter by status (denied interactions only)
curl -s 'http://localhost:7300/v1/usage?status=denied:open%20deny&collective_id=c0' | python3 -m json.tool
```

Expected: at least one row with `caller_username == "sam"`, `agent_name == "tell-me-a-secret"`. T3.9 asserts.

Other filters available: `agent=<uuid>`, `since=YYYY-MM-DD`. Combine freely. The `collective_id` parameter is **required** — internal services scope every query by it (Wave 0 tenant isolation).

## Why this shape

- **One source of truth (`outbox_events`)** transactionally tied to the gateway's decision. If the gateway commits a denial, the event ships. If the gateway crashes mid-write, neither row exists.
- **Logger and meter are independent.** Logger drains the outbox; meter projects from the immutable interactions log. Either can be reset and re-run without affecting the other. Meter restart re-derives from its checkpoint forward — never double-counts.
- **More projections are cheap** — adding a "per-engagement-level" rollup, a "per-collective" rollup, or a billing-grade projection is just another consumer reading `interactions`.

## What you learned

- The outbox pattern gives you "exactly-once-ish" delivery without Kafka
- Multiple consumers read the same event log without stepping on each other
- The meter is `INSERT … ON CONFLICT … UPDATE` with a per-consumer checkpoint — boring, safe, restartable
- Every aggregate visible at the meter's HTTP endpoint is derivable from `interactions` alone

## Next

[Tutorial 4: Architecture Walkthrough](./architecture-walkthrough.md) — one request, traced through every service.
