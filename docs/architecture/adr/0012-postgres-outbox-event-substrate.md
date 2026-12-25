# ADR-0012: Postgres outbox as event substrate

## Status

Accepted — 2026-05-19

## Context

The platform has multiple consumers of interaction events:

- The logger writes them into `interactions`.
- The meter projects them into `usage_aggregates`.
- The notifier derives notifications from question/review interactions.
- The future audit/billing pipelines consume the same stream.

For Phase 1 we need a reliable event-distribution mechanism. Options:

- **Dedicated event broker** (NATS, Kafka, Redis Streams). Industry-standard for event-driven systems; operational complexity.
- **Postgres outbox table**. Single shared database, well-understood semantics, no extra moving parts.
- **Direct service-to-service calls.** Tight coupling, no fan-out.

PRD NFR3 explicitly calls out async event production.

## Decision

**Postgres outbox** as the event substrate for Phase 1 and Phase 2.

- The gateway writes an event row to `outbox_events` **in the same transaction** as the state change (e.g. a question insert, an ACL update). State and event commit together or not at all.
- Each consumer polls `outbox_events WHERE processed_at IS NULL` every 500ms, processes its events, marks them `processed_at` with its consumer name. Idempotent per (event_id, consumer).
- Consumers run independently — a slow logger doesn't block the meter.
- Each event carries: `event_type`, `payload` (JSONB), `collective_id`, `created_at`, `processed_at`, `consumer`.

When event volume justifies it, swap for NATS/Kafka with no changes to producers (they keep writing to outbox; a separate process becomes the broker bridge).

## Consequences

**Positive:**
- Transactional consistency between state and events; no "wrote the row but failed to publish" failure mode.
- Single ops surface (Postgres) — no broker to deploy, secure, or monitor in Phase 1.
- Replay is trivial — re-run consumers with a different `consumer` name to backfill.
- Tutorial 3 ("Observability") walks through the chain end-to-end with one `psql` open.

**Negative:**
- Polling latency (500ms) is fine for Phase 1; not great for low-latency push.
- All consumers share Postgres write load — not a problem at Phase 1 scale.
- "Postgres is the message broker" surprises engineers used to Kafka.

## Alternatives considered

- **NATS / Kafka from day one.** Operationally heavier; faster than we need at Phase 1 scale; can land later without producer changes.
- **Direct service calls.** Tight coupling; back-pressure becomes a problem; loses the audit-trail benefit of the outbox.
- **Postgres LISTEN/NOTIFY only (no outbox).** Loses durability — a missed NOTIFY is lost; outbox+poll is more robust.

## References

- [`tools/migrate/migrations/00001_baseline.sql`](../../../tools/migrate/migrations/00001_baseline.sql) — outbox_events schema
- [`services/logger/main.go`](../../../services/logger/main.go), [`services/meter/main.go`](../../../services/meter/main.go), [`services/notifier/main.go`](../../../services/notifier/main.go) — consumers
- [`tutorial/observability.md`](../../feature-reference/observability.md)
- PRD NFR3
