# Tutorial 25: Demand-signal retention (ADR-0035)

[Tutorial 21](./demand-signals.md) captures demand signals and masks PII in them at write. This tutorial covers the other half of the data-protection story: signals don't live forever. The logger **hard-deletes** `demand_signals` older than a retention window, so the collective keeps only *recent, recurring* demand — which is all the gap report (FR24) and suggestions (FR25) ever cared about.

The automated twin is [`tests/e2e/25-demand-retention.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/25-demand-retention.sh).

## Why

Even with PII masked, hoarding demand telemetry indefinitely is a data-minimisation problem (the data-protection track behind FR74–76). The longer demand text lives, the bigger the exposure for no product gain. So signals get a bounded lifetime.

## How it works

The **logger** owns `demand_signals` (it's the only writer — it drains `demand.unmatched` into the table), so it also prunes them:

- a sweep runs **once at startup** and then on a slow ticker;
- it hard-deletes every row with `occurred_at` older than the window;
- a failed sweep is logged, not fatal — it retries next tick.

Two env knobs (see [ADR-0035](../architecture/adr/0035-demand-signal-retention.md)):

| Env | Default | Meaning |
|---|---|---|
| `DEMAND_RETENTION_DAYS` | `90` | window; rows older than this are deleted. `<= 0` disables retention. |
| `DEMAND_RETENTION_SWEEP_SECONDS` | `3600` | how often the sweep runs. |

In **dev and CI the sweep is set to 5s** so it's observable; production uses the hourly default.

## See it (T25.1–T25.3)

Seed one aged signal (100 days old) and one fresh, then wait a sweep cycle:

```bash
docker compose exec -T postgres psql -U collective -d collective -c "
  INSERT INTO demand_signals (collective_id, outbox_id, caller_partner, query_text, signal_type, occurred_at)
  VALUES
    ('0c000000-0000-0000-0000-000000000000', gen_random_uuid(), '00000000-0000-0000-0000-000000000003', 'retention-aged-marker',  'discover-empty', now() - interval '100 days'),
    ('0c000000-0000-0000-0000-000000000000', gen_random_uuid(), '00000000-0000-0000-0000-000000000003', 'retention-fresh-marker', 'discover-empty', now());"

sleep 8   # one dev sweep cycle

docker compose exec -T postgres psql -U collective -d collective -c "
  SELECT query_text FROM demand_signals WHERE query_text LIKE 'retention-%-marker';"
```

Expected: only `retention-fresh-marker` remains — the 100-day-old row (past the 90-day window) was hard-deleted.

## What you learned

- Demand signals have a **bounded lifetime**; the logger enforces it in-process (no cron, no extra service).
- Retention keys off `occurred_at` (when the demand happened) and is a **hard delete** — PII is already minimised at write, so an aged row has no residual value worth keeping.
- Gap reports and suggestions are therefore implicitly windowed to the retention horizon, which matches what they're for.

## What's NOT here yet

- **Data-subject deletion** (FR74/FR76 — remove a *specific* Partner's data on request) is a separate compliance workstream; this is blanket age-based minimisation only.
- **Partitioning / partition-drop** if demand volume ever makes a windowed `DELETE` expensive (premature today — ADR-0035).

## Next

[Tutorial 26 — Agent recommendations](./agent-recommendations.md) (FR25, part 2): suggesting *existing* agents that match your recurring patterns.
