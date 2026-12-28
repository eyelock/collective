# ADR-0137 — Notifier checkpoint advances on the batch it read, not a global MAX

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-06-27
**Builds on:** ADR-0012 (Postgres outbox substrate), ADR-0030 (notification projection), ADR-0129 (projection-integrity — the same "silent projection loss" failure class)
**Supersedes:** —

---

## Context

The notifier projects `interactions` rows into per-Partner `notifications`
(ADR-0030). Like the meter, it is a checkpointed projection: it keeps a
`notifier_checkpoint.last_recorded_at` watermark and each tick (200ms in
dev/CI, `NOTIFIER_POLL_INTERVAL`) reads the rows past it, derives
notifications, and advances the watermark.

`interactions.recorded_at` is the **logger's** insert time
(`DEFAULT now()`), not the gateway's `occurred_at`. The logger is the single
writer of `interactions` and drains the outbox sequentially, so `recorded_at`
is monotonic in commit order — exactly the property a timestamp watermark
needs.

Tutorial 13 step **T13.4** ("Kai's inbox shows `review_opened`") failed
intermittently. The cause was not tail latency (two async hops exceeding the
poll window under load).

### What actually happened

`projectOnce` advanced the watermark to a **separately-queried global
`MAX(recorded_at)` over the whole table**, run as its own statement:

```go
rows := pool.Query(`... WHERE recorded_at > $since ORDER BY recorded_at LIMIT 500`) // snapshot A
maxRecordedAt := pool.QueryRow(`SELECT COALESCE(MAX(recorded_at), $since) FROM interactions`) // snapshot B
// ... project the rows from A ...
UPDATE notifier_checkpoint SET last_recorded_at = maxRecordedAt
```

The batch SELECT and the `MAX` read are **two queries, two snapshots**. A
logger insert that commits in the window *between* them is:

- **counted by `MAX`** (snapshot B sees it) → the watermark jumps to its
  `recorded_at`, but
- **absent from the batch** (snapshot A did not) → it is never projected, and
- `recorded_at > since` is **strict**, so it can never be selected again.

Permanent silent drop. No amount of polling recovers it — the notification row
is never written.

### Captured evidence

Reproduced deterministically by opening reviews concurrently with a burst of
assistant interactions (so a row reliably commits inside the two-query gap):

```
review_opened recorded_at : 2026-06-26 23:11:32.575879+00
notifier checkpoint       : 2026-06-26 23:11:33.092282+00   ← already past the review
notifications WHERE subject_id=<TID> AND type='review_opened' : 0   ← never projected
```

The review's `recorded_at` (`…32.575879`) committed in the gap; the checkpoint
had advanced to a later assistant row (`…33.092282`); the review was never in
any batch and is now `< since`. This is a projection race (not tail latency,
not a read-path cap): `/v1/notifications` orders newest-first and unseen-only,
so a row that *exists* is always visible — but this row never existed.

The meter's `projectOnce` has **never** shown this, because it derives its
watermark from the batch it actually read (`maxRecordedAt` accumulated over the
processed rows) and returns without advancing on an empty batch. The notifier
was the lone projection using a cross-snapshot global MAX.

## Decision

The notifier watermark advances **only to the greatest `recorded_at` among the
rows the batch actually SELECTed** — never to a separately-queried MAX. On an
empty batch the checkpoint is left parked. This makes the notifier structurally
identical to the meter (ADR-0030's sibling projection):

- A watermark value is only ever a `recorded_at` we read **and processed** in
  the same snapshot, so a row can never be skipped over before it is projected.
- The strict `recorded_at > since` boundary is safe: we never advance past a
  row we did not emit.
- The latent `LIMIT 500` truncation bug is fixed for free — with the global
  MAX, a backlog over 500 rows advanced the checkpoint past rows 501+ and
  dropped them; advancing to the batch max processes the remainder on the next
  tick.

The E2E test was correct and is unchanged: `poll_until` on T13.4/T13.6 already
tolerates real latency; the projection was dropping the row, not delivering it
late.

## Consequences

- **Deterministic delivery.** Every `interactions` row that yields a
  notification is projected exactly once; none can be skipped by a commit
  landing inside a query gap. T13.4 passes 20× consecutively, and the
  concurrent-open reproduction (which reliably skipped pre-fix) shows 40/40
  clean.
- **Other pipeline-polling steps still hold.** T13.6 (`review_turn`), T13.4,
  and every other `notif_present`/`poll_until` step elsewhere read the same
  projection; they were never latency-bound, so tightening *when* the watermark
  advances only removes drops — it cannot make a delivered notification later
  than the projection cadence already allows. The meter step (T13.13) is
  untouched; it already used this pattern.
- **Empty-batch parking.** When the only new `interactions` are types the
  notifier doesn't fan out (`probe`; `discussion` lands in a separate table and
  feed), the checkpoint parks until the next notification-bearing row — which
  is itself a matching row that moves it. No real notification is delayed,
  because a probe-only window has nothing to deliver. This matches the meter's
  empty-batch behaviour.
- **Scope.** Pure notifier-projection change; no schema change, no event-contract
  change, no change to `recorded_at` semantics or to any other consumer.

## Amendment 2026-12-27 — a feed with concurrent writers is marked, not watermarked

A timestamp watermark needs `recorded_at` to follow commit order. `recorded_at`
is `now()`, the writing transaction's start, so that holds only where one
process writes the feed, one autocommitted row at a time:

| Feed | Writer | Consumer position |
|---|---|---|
| `interactions` | logger | watermark (notifier, meter) |
| `discussion_message_events` | logger | watermark (notifier) |
| `schedule_events` | gateway, inside concurrent booking transactions | **per-row mark** |

For `schedule_events` the watermark lost events: a transaction that began before
another and committed after it left a row behind the watermark, never to be
read. The notifier now selects `notified_at IS NULL` and sets it on exactly the
rows it read, in the transaction that writes their notifications.
`notifier_checkpoint` keeps a progress mark for that feed but selects nothing,
so resetting it does not re-derive; clearing `notified_at` does.

A second writer for `interactions` or `discussion_message_events` (another
logger instance, or a service inserting directly) would break the watermark and
needs the same per-row mark.
