# ADR-0129 — Outbox dead-letter + projection-integrity sweep

**Status:** Accepted
**Implementation:** Implemented (PR #310)
**Date:** 2026-06-23
**Builds on:** ADR-0012 (Postgres outbox substrate), ADR-0117 (the `llm.usage` → `llm_usage` projection this hardens), ADR-0035 (the retention sweep-loop pattern this reuses), ADR-0030 (the `outboxStore` repository seam)
**Supersedes:** —

---

## Context

The logger is the sole consumer of `outbox_events`: it polls
`WHERE processed_at IS NULL`, projects each event into its domain
(`interactions`, `demand_signals`, `discussion_message_events`, and — since
ADR-0117 — the `llm_usage` ledger), and on success stamps
`processed_at = now(), consumer = 'logger'`. Two gaps made a metering failure
silent:

1. **No bounded retry.** A poison event — a malformed payload, or one whose
   projection INSERT always fails (an FK violation, a CHECK violation) — returns
   an error from `handleEvent`, which the drain logs and `continue`s past,
   leaving `processed_at` NULL. It is re-read and re-fails **every 500ms
   forever**, with no ceiling and no durable signal. There is no dead-letter state.

2. **Unknown types are marked processed.** `parseEvent`'s `default` branch
   returns `Skipped`, so the drain stamps `processed_at`/`consumer='logger'` and
   moves on. This is correct for forward-compatibility (a logger must not block
   the queue on an event type it doesn't own) — but it means a **stale logger
   build that predates a projection** silently consumes those events as
   "unknown". A logger binary without the ADR-0117 `case "llm.usage"` leaves `llm.usage` rows
   `processed_at`-set, `consumer='logger'`, with **zero** `llm_usage` rows and
   **$0** cost, and nothing observable says so.

Cost silently reading $0 with no signal is the failure that matters. Whatever
the root cause (stale build, a future binding regression, a price-book bug),
the platform must make the loss **visible**.

## Decision

Add a **dead-letter terminal state** to the outbox and a **projection-integrity
sweep** to the logger.

### Schema (migration `20260623163548_outbox_dead_letter.sql`)

`outbox_events` gains three columns:

- `attempts INT NOT NULL DEFAULT 0` — failed handle attempts.
- `failed_at TIMESTAMPTZ` — set when the event is dead-lettered; NULL otherwise.
- `last_error TEXT` — the most recent failure reason (bounded to 1000 chars), for triage.

The pending partial index is swapped from `WHERE processed_at IS NULL` to
`WHERE processed_at IS NULL AND failed_at IS NULL` so the drain scan stays
index-served while skipping dead-lettered rows.

An event therefore has three states, kept distinct:

| State | `processed_at` | `failed_at` | In pending scan? |
|---|---|---|---|
| pending / retrying | NULL | NULL | yes |
| succeeded | set | NULL | no |
| dead-lettered | **NULL** | set | no |

`processed_at` is **never** stamped on a dead-letter: "failed" must not
masquerade as "succeeded", and a poison event must not pollute the
processed-but-unprojected integrity signal.

### Bounded retry + dead-letter

On a `handleEvent` error the drain calls `RecordFailure(id, err, maxAttempts)`
instead of marking the event processed. One statement increments `attempts`,
stores `last_error`, and stamps `failed_at` once `attempts >= maxAttempts`
(`LOGGER_MAX_ATTEMPTS`, default 5). A transient failure (the whole DB is down)
never burns attempts — `PendingEvents` itself errors first, so nothing is read;
attempts only accrue on events we read but cannot project, which is the poison
signature. A dead-lettered event drops out of the scan: bounded, visible, never
infinite-looped nor silently dropped.

### Projection-integrity sweep

A background loop (mirroring the ADR-0035 retention sweeps,
`LOGGER_INTEGRITY_SWEEP_SECONDS`, default 300) logs a WARN when it finds either
silent-loss signal:

- **dead-lettered count** — `failed_at IS NOT NULL`.
- **unprojected `llm.usage`** — events with `event_type='llm.usage'`,
  `processed_at IS NOT NULL`, and **no** matching `llm_usage` row. This is the
  signature of the stale-build case above; in steady state it is 0, so any nonzero value is a
  regression sentinel.

A clean sweep logs nothing (steady-state quiet); the WARN message
`"outbox projection integrity breach"` + nonzero counts is the alerting hook.
The logger has no HTTP surface, so a structured log line is the metric surface,
consistent with the retention sweeps.

### Reconcile

Already-stuck events (processed by a stale build, no ledger row) are re-armed by
`make reconcile-llm-usage`: it resets `processed_at`/`consumer` to NULL for
unprojected, non-dead-lettered `llm.usage` events so the running logger
re-projects them. Safe to re-run — the `llm_usage` INSERT carries
`ON CONFLICT (outbox_id) DO NOTHING`, so a re-insert of one that did land is a
no-op.

## Consequences

- A malformed or always-failing event is now bounded (default 5 attempts ≈ 2.5s)
  and surfaced, not an infinite 500ms loop.
- The exact "$0 with no signal" failure is observable within one sweep interval.
- The outbox contract grows a terminal failure state; the logger remains the
  sole consumer, so no other service is affected by the new columns.
- `last_error` stores upstream error text — bounded, and it contains no payload
  body, only the projection error string.
- Dead-letter is deliberately **not** auto-retried after a fix; an operator
  inspects `last_error`, fixes the cause, and re-arms (clear `failed_at`, or
  reconcile for the `llm.usage` case). Auto-replay of dead-letters is out of
  scope.

## Alternatives considered

- **Error on unknown event types instead of skipping** — breaks
  forward-compatibility (gateway may emit an event the logger legitimately
  ignores) and would itself stall the queue. The integrity sweep is the right
  backstop: it targets the *specific* high-value projection (`llm.usage`) rather
  than punishing all unknowns.
- **Mark dead-letters `processed_at`** — simpler scan predicate, but conflates
  failure with success and hides poison events from the integrity signal.
- **A separate `dead_letter_events` table** — more moving parts; the event row
  already holds everything, and keeping it in place preserves the audit trail and
  the option to re-arm in situ.
