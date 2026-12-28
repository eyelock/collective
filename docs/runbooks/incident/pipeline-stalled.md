<!-- audience: operator -->
# Incident — usage or notifications not updating

> **Stub.** First-response commands only; the fix steps are not yet written up.

## Symptom

The app works, but downstream projections lag or stop: usage totals don't move,
notifications don't arrive. The gateway never writes these tables directly —
everything flows `outbox_events → interactions → {usage_aggregates, notifications}`
— so a stall is somewhere in that chain, not in the gateway.

## The pipeline (for reference)

- **logger** drains `outbox_events → interactions` every 500ms (sole consumer,
  idempotent via `processed_at`; poison events are dead-lettered via `failed_at`).
- **meter** projects `interactions → usage_aggregates` every 500ms via
  `meter_checkpoint(last_recorded_at)`.
- **notifier** projects `interactions → notifications` every 500ms via
  `notifier_checkpoint(last_recorded_at)` (re-derivable by resetting the checkpoint).
  Booking notifications are the exception: the notifier marks each
  `schedule_events` row in `notified_at`, so a backlog there is rows where it is
  empty.

## First commands

Set the names for your box first
([which box](service-down.md#first--which-box-and-which-channel)). On a
three-layer box each channel has its own database and its own workers, so these
check one channel.

```bash
# single-stack box
infra=collective-prod app=collective-prod db=collective
# three-layer box (instead of the line above); channel is prod or edge
channel=prod; infra=collective-infra app=collective-$channel db=collective_$channel
```

```bash
# Is the outbox backing up?
docker exec "$infra-postgres-1" psql -U collective -d "$db" -tAc \
  "SELECT count(*) FROM outbox_events WHERE processed_at IS NULL;"

# Anything dead-lettered?
docker exec "$infra-postgres-1" psql -U collective -d "$db" -tAc \
  "SELECT count(*) FROM outbox_events WHERE failed_at IS NOT NULL;"

# Are the three workers alive?
for s in logger meter notifier; do
  echo "$s: $(docker ps -a --filter "name=$app-$s-" --format '{{.Status}}')"
done
```

## Suspects to write up

- **Duplicate logger** — two instances insert duplicate `outbox_id`; enforce one.
- **Stale logger build** — can stop `llm.usage` projecting
  (ADR-0129); confirm the deployed image, not just that the process is up.
- **Checkpoint stalled** — meter/notifier wedged on a checkpoint; the notifier
  checkpoint is safe to reset (it re-derives from `interactions`).
- **Timing, not failure** — three 500ms ticks must land; give it ~2s before
  declaring a stall.

## Related

- [service-down.md](service-down.md) — the logger / meter / notifier rows
