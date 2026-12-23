# ADR-0034: Demand signals — capturing unmatched demand for gap awareness

**Status:** Accepted
**Implementation:** Implemented — substrate (PR1): `demand_signals` table, `demand.unmatched` event, gateway `POST /v1/demand-signal`, Concierge no-match detection, logger projection. **FR24 gap reports (PR2):** gateway `GET /v1/demand/report` (collective-wide aggregation, strong/weak split, weighted score) + Concierge `/v1/gaps` proxy + CLI `gaps` + web `/gaps`. **FR25 suggestions (PR3):** gateway `GET /v1/suggestions` (per-Partner recurring patterns, advisory prompts) + Concierge `/v1/suggestions` proxy + CLI `suggestions` + web `/suggestions`. **Redaction (PR4):** `query_text` is PII-masked at the gateway before storage (`redactQueryText`); **retention (PR5, [ADR-0035](./0035-demand-signal-retention.md)):** the logger prunes aged signals. **FR25 recommend-existing (PR6):** `/v1/suggestions` also surfaces existing unused agents whose name/description now matches a recurring pattern (`action: try_agent`). The workstream (#7) is landed across PR1–PR6.
**Date:** 2026-05-24
**Supersedes:** —
**Superseded by:** —

## Context

PRD **FR24** ("surface capability gap reports derived from unmatched request patterns in the event stream") and **FR25** ("suggest relevant agents based on recurring request patterns") both assume the event stream already records *unmatched* requests. It does not.

- The Concierge's `GET /v1/discover` is a pure read-through over the registry — it emits **nothing**.
- The gateway only emits **agent-scoped** events: `interaction.executed` and `interaction.denied`. Both name an agent.
- So a request that matches *no* agent — the very thing a gap report is made of — leaves no trace anywhere.

Gap awareness therefore needs a **prerequisite**: a durable signal for "a Partner asked, and nothing could serve them." Without it, FR24/FR25 have no source data.

## Decision

1. **A new event class, `demand.unmatched`, and a new `demand_signals` table** — a *sibling* of `interactions`, not a row in it. `interactions` requires `agent_id NOT NULL` and an `engagement_level` in a fixed enum; an unmatched request has **no agent and no engagement**. Forcing it into `interactions` would break those invariants and pollute the usage/billing projections that read from it. `demand_signals` is its own projection target.

2. **The Concierge detects no-match in two places**, as pure, unit-tested functions:
   - **`probe-all-declined`** (the strong signal) — a `/v1/probe` slate where no candidate reports `can_handle: true` (an ACL-denied probe counts as a decline).
   - **`discover-empty`** (the weak signal) — a `/v1/discover` text search that matched zero agents. A keyword miss is not always a true gap, so reports should weight it below `probe-all-declined`.

3. **The Concierge stays Postgres-free.** It holds no database connection by design (it is the client surface, not a data owner). On a no-match it `POST`s to a new gateway endpoint, **`POST /v1/demand-signal`**, which emits the `demand.unmatched` event through the **existing outbox seam** — the same write-ahead path `interactions` uses. The logger drains it into `demand_signals`. Emission is best-effort: a failed signal must never break the discovery/probe response the caller actually asked for.

4. **Identity comes from the verified JWT, never the body.** The gateway stamps `caller_partner` + `collective_id` from the token the Concierge forwards — a Partner can only log demand under their own identity, scoped to their own collective.

5. **Visibility is collective-wide.** There is no operator/admin role in the model yet, so a gap report is a collective-level artefact, not an operator-only one. (When an operator role lands, scoping can tighten.)

## Consequences

- The event stream now has a **non-interaction event class**. The logger gained a second projection target (`demand_signals`); its parse step branches on event type. `meter` and `notifier` are unaffected — they project from `interactions`, which `demand.unmatched` never enters.
- **Redaction and retention.** `query_text` is PII-masked at the gateway before storage (`redactQueryText`), and aged signals are pruned by the logger ([ADR-0035](./0035-demand-signal-retention.md)).
- `discover-empty` will be noisier than `probe-all-declined`; downstream reports must treat the two signal types differently rather than summing them.
- The Concierge keeps its clean "no data ownership" posture — all writes remain behind the gateway's outbox.

## Alternatives considered

- **Store the gap as a row in `interactions` with a sentinel agent.** Rejected — violates `agent_id NOT NULL`, needs a fake agent UUID, and pollutes `usage_aggregates` / billing with non-interactions.
- **Let the Concierge write `demand_signals` directly.** Rejected — the Concierge would need DB credentials and would have to re-implement the tenant-scoping + outbox discipline that already lives in the gateway. Keeping it Postgres-free preserves the trust boundary.
- **Infer gaps offline** by scanning request logs. Rejected — no durable signal exists to scan, and log-scraping can't capture the `probe-all-declined` nuance (which depends on per-agent `can_handle` verdicts the logs don't carry).

## References

- PRD **FR24** (capability gap reports), **FR25** (agent suggestions from patterns)
- [ADR-0012 — Postgres outbox event substrate](./0012-postgres-outbox-event-substrate.md) — the write-ahead path this reuses
- [ADR-0030 — Domain logic + repository seam](./0030-domain-logic-and-repository-seam.md) — the `outboxStore` seam the gateway/logger emit + drain through
