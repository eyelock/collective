# ADR-0006: Separate services from day one

## Status

Accepted — 2026-05-19

## Context

A common pattern for early-stage projects is "monolith first, split later." It's quick, avoids premature distribution complexity, and lets the team focus on business logic.

Collective is shaped differently:

- Phase 1's gateway has a strict <200ms p95 latency budget (NFR1).
- The concierge runs LLM workloads (long-lived, occasionally bursty); the gateway must remain responsive while LLMs are slow.
- Multiple downstream consumers of the same event stream (logger, meter, notifier) are explicit in the design.
- Phase 3's multi-collective story needs operational independence per collective per NFR23/NFR24.
- The design intentionally separates concerns (auth, registry, gateway, projection) for clarity.

A monolith at Phase 1 would have to be split later under deadline pressure.

## Decision

**Separate services from day one.** Each service in `services/<name>/` has its own:

- HTTP listener and port (gateway 7100, registry 7101, concierge 7200, meter 7300, notifier 7400, web 7500).
- Database connection pool — they share a database in dev but never read each other's tables directly.
- Build and test artifacts.
- mprocs pane in local dev so failures and logs are clearly attributed.

Services communicate via HTTP/JSON for synchronous calls and the Postgres outbox for events (see ADR-0012).

## Consequences

**Positive:**
- Each service's surface area stays small; ownership is clear.
- Latency budgets are per-service and observable independently.
- A slow concierge LLM call doesn't block gateway interact requests.
- Multi-collective scaling (Phase 3) is incremental — services can be replicated independently.

**Negative:**
- Operational overhead: 6 processes to keep running, each with its own startup and health.
- Cross-service refactors (e.g. the C3 `subject_id` rename) require coordinated edits.
- Local dev needs orchestration (`mprocs`, `make dev`).

## Alternatives considered

- **Monolith first, split later.** Defers the inevitable split; "later" usually means "under pressure".
- **Modular monolith (one binary, multiple internal packages).** Same code organisation benefits without distribution overhead; loses per-service latency budgets and independent scaling; would need refactoring anyway for Phase 3 multi-collective.

## References

- [`overview.md`](../overview.md) — components and ports
- ADR-0012 (Postgres outbox for events)
- PRD NFR1, NFR15, NFR23, NFR24
