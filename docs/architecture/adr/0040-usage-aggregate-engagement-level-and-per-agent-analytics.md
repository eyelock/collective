# ADR-0040: Engagement-level on the usage aggregate + per-agent analytics

**Status:** Accepted
**Implementation:** Implemented — `usage_aggregates` gains `engagement_level` (in the key) + a denormalised `owner_partner`; the meter exposes `GET /v1/analytics/agents` and a `group_by=owner` rollup. Web `/analytics` (FR73) reads them.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

FR73 asks Partners to see per-agent interaction analytics — **request volume, response times, escalation rates, and common topics** — "derived from the event stream". This is the analytics half of Phase 3 #5 (recognition & dashboards).

The meter already projects `interactions` into `usage_aggregates`, keyed `(collective_id, caller_partner, agent_id, period_day, status)`. Mapping FR73 against what that projection can answer today:

- **request volume** — yes, `SUM(interaction_count)` per agent.
- **escalation rate** — escalation isn't a status; it's `engagement_level IN ('review','consultancy')`. But `engagement_level` **isn't in the aggregate** — only `status` is. So escalation can't be read off the projection.
- **response times** — `duration_ms` exists in the Partner-runtime response contract but is **never persisted** to the outbox or `interactions`. There is no queryable latency anywhere.
- **common topics** — `demand_signals` is collective-wide and has **no `agent_id`**; by definition it records demand *no* agent served. Per-agent topics have no data source.

So FR73 splits into "cheap, read-side" (volume, status mix, escalation) and "needs a new foundation" (latency, topics). The decision below ships the read-side properly and stages the rest as their own deliberate slices rather than faking them.

## Decision

1. **Add `engagement_level` to the `usage_aggregates` primary key.** The projection comment already anticipated per-engagement-level rollups "from the same source"; `interactions.engagement_level` is right there. This is what makes escalation rate a property of the projection, not a re-query of the raw stream.

2. **Add `owner_partner` as a denormalised attribute** (not in the key — it's functionally determined by `agent_id`, set on insert, never updated on conflict). It powers owner-side rollups: FR52's "interactions your agents served" (this PR) and the future FR46 `agent_owner` cost split, which otherwise needed its own join. One column, two consumers, no second source of truth.

3. **`usage_aggregates` is a derived projection; reshape it by rebuild, not migration gymnastics.** `interactions` is the source of truth. Changing the aggregate's key shape means: alter the table → `TRUNCATE usage_aggregates` → reset `meter_checkpoint` → let the meter re-project. Documented in `postgres-init.sql`. No backfill script, no risk of a half-migrated aggregate.

4. **New read endpoint `GET /v1/analytics/agents`** on the meter, JWT-scoped by collective (ADR-0031), returning per-agent `{ total, by_status, by_engagement, escalations, escalation_rate }`. Escalation rate = `(review + consultancy) / total`, computed in Go from the engagement breakdown (pure, unit-tested). A `group_by=owner` mode is added to the existing `/v1/usage` for the owner rollup.

5. **Latency percentiles and per-agent topics are explicitly deferred**, each to its own slice:
   - **Latency** needs `duration_ms` threaded through gateway → outbox → logger → an `interactions.duration_ms` column → meter. That touches the safety-critical gateway write path and is out of scope for this read-side lane.
   - **Per-agent topics** needs probe-candidate instrumentation in the discovery path (which agents were considered/declined), which belongs to the demand/Concierge domain, not metering.
   The `/analytics` page names both as "not shown yet" so the gap is honest, not silent.

## Consequences

- **Escalation rate is now a first-class, cheap read** — no event-stream scan, no new write path. The headline FR73 metric ships in a read-only PR.
- **`owner_partner` de-risks FR46.** When cost distribution's `agent_owner` method is built, the attribution column already exists and is already populated.
- **The aggregate is wider and its key has one more column.** Cardinality grows modestly (one extra dimension that's low-arity: five engagement levels). The `idx_usage_aggregates_owner` index keeps owner rollups fast.
- **Reshape requires a rebuild on existing DBs.** In dev/CI the init script handles a fresh DB; a live DB needs the truncate + checkpoint-reset noted above. Acceptable for a derived projection; called out so it isn't a surprise.
- **FR73 ships partial, but honestly and without shortcuts.** The deferred halves have a written home (this ADR) and a visible "not yet" in the UI, rather than a fabricated number.

## Alternatives considered

- **Query `interactions` directly for analytics instead of widening the aggregate.** Rejected — it bypasses the projection the meter exists to maintain, and re-scans raw rows per request. Widening the projection keeps reads O(agents), not O(interactions).
- **Approximate latency from `recorded_at − occurred_at`.** Rejected — that's pipeline lag (outbox drain), not agent response time; it would be a misleading number. Better to show nothing until real `duration_ms` is persisted.
- **Ship escalation as a `status` value** (`status='escalated'`). Rejected — engagement level is the existing, correct model for the assistant→review→consultancy spectrum; inventing a parallel status would fork the taxonomy.
- **Put `owner_partner` in the key.** Rejected — it's functionally determined by `agent_id`; keying on it would be redundant and risk owner-transfer edge cases splitting a day's rollup.

## References

- PRD **FR73** (per-agent analytics), Phase 3 #5
- [ADR-0031 — service-to-service auth hardening](./0031-service-trust-boundary-and-auth-model.md) — JWT-local, collective-from-token scoping
- [ADR-0033 — cost-distribution model & billing RBAC](./0033-cost-distribution-model-and-billing-rbac.md) — the `agent_owner` method that will reuse `owner_partner`
- [ADR-0041 — recognition badge framework](./0041-recognition-badge-framework.md) — the FR52 sibling shipped alongside this
- Tutorial: [`docs/feature-reference/recognition-dashboards.md`](../../feature-reference/recognition-dashboards.md)

## Amendment: who sees analytics and usage

`GET /v1/analytics/agents`, and `GET /v1/usage` in every grouping and format, return only what the caller may see.

| Caller | `/v1/analytics/agents` | `/v1/usage` |
|---|---|---|
| Admin (`collective:admin`) | every agent in the collective | every agent in the collective |
| Agent owner | the agents they own | the agents they own |
| Any member | collective-owned agents | collective-owned agents, and their own calls to other members' agents |

Ownership is the agent's current owner (`agents.owner_partner`), not the `owner_partner` copied onto a usage row. The analytics consent opt-out (ADR-0056) and the withdrawn-agent exclusion (ADR-0055) apply to admins and owners alike. The permission check is the one ADR-0037 describes.
