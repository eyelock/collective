# notifier

Projects per-Partner notifications from the interactions log.

Phase 1 supports two notification types:

| Type | Triggered by | Recipient |
|---|---|---|
| `question_received` | `engagement_level=question, status=ok` | owner_partner (the target) |
| `question_answered` | `engagement_level=question, status=answered` | asker (from `response_payload.answered_for`) |

Reads from `interactions` (like the meter), not the outbox — so it doesn't compete with the logger and can be re-derived from scratch by resetting `notifier_checkpoint`.

Booking notifications come from `schedule_events`, which the gateway writes in concurrent booking transactions. That feed is not read by time: each row is marked in `notified_at` once handled, so resetting the checkpoint does not replay it ([ADR-0137](../../docs/architecture/adr/0137-notifier-checkpoint-single-snapshot-watermark.md)).

Idempotent via the `(recipient_partner, notification_type, question_id)` unique index — re-running cannot double-insert.

## Schema

```sql
notifications (
  id, recipient_partner, notification_type,
  question_id, preview,
  created_at, seen_at
)
notifier_checkpoint (consumer, last_recorded_at, updated_at)
```

## Health

`GET /health` — DB ping. Default port `:7400` (override with `NOTIFIER_PORT`).

The notification read + mark-seen endpoints live on the **gateway** at `/v1/notifications` and `/v1/notifications/{id}/seen` (auth-protected). The notifier itself only writes; reads belong with the rest of the gateway's authenticated surface.

## PRD mapping

- FR30 — Partners can receive notifications when their agents handle requests
  (Phase 1 covers the question lifecycle; full assistant-interaction
  notifications layer in later)

## Tests

`go test ./...` covers `deriveNotifications` table-driven across every
status/engagement permutation plus `extractField` edge cases.
