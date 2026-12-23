# logger

Event consumer — drains the Postgres outbox into the `interactions` table (the interaction history domain).

## How it works

Polls `outbox_events WHERE processed_at IS NULL AND failed_at IS NULL` every 500ms, processes a batch of up to 100 events per tick, and marks each one `processed_at = now(), consumer = 'logger'` on success.

Projects several event types into their respective domains:
- `interaction.executed` / `interaction.denied` → `interactions` (auditable history)
- `demand.unmatched` → `demand_signals` (ADR-0035)
- `discussion.message` → `discussion_message_events` (ADR-0051)
- `llm.usage` → `llm_usage` ledger, priced against `llm_price_book` (ADR-0117)

Unknown event types are **marked processed** (skipped, not projected) — the drain ignores types it doesn't own so a single unknown event can't block the queue. The integrity sweep (below) is the backstop that catches a projection it *should* have made but didn't.

### Failure handling — bounded retry + dead-letter (ADR-0129)

A failed `handleEvent` (malformed payload, or a projection INSERT that errors) is recorded via `RecordFailure`, **not** marked processed: `processed_at` stays NULL so the event retries. `attempts` is incremented each time; once it reaches `LOGGER_MAX_ATTEMPTS` (default 5) the event is **dead-lettered** (`failed_at` stamped, `last_error` kept) and drops out of the pending scan — so a poison event is bounded and visible, never infinite-looped nor silently dropped.

### Projection-integrity sweep (ADR-0129)

A background sweep (every `LOGGER_INTEGRITY_SWEEP_SECONDS`, default 300) logs a WARN when it finds either silent-loss signal: events dead-lettered, or **processed `llm.usage` events with no `llm_usage` row** (usage would be unmetered). To re-arm the latter for re-projection after the cause is fixed: `make reconcile-llm-usage`.

## PRD Mapping

- FR43 — Logging consumer reads from the event stream
- NFR3 — async event production; consumer falling behind does not impact gateway
- NFR33 — basic schema validation; on failure the row is retried then dead-lettered (ADR-0129), never silently marked processed

## Run

```bash
make dev   # boots logger alongside gateway + concierge

# Or directly:
cd services/logger && go run .
```

No HTTP surface; observe via Postgres:

```bash
docker compose exec postgres psql -U collective -d collective \
  -c "SELECT agent_name, status, occurred_at FROM interactions ORDER BY occurred_at DESC LIMIT 10"
```
