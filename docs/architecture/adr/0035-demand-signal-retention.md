# ADR-0035: Demand-signal retention

**Status:** Accepted
**Implementation:** Implemented — the logger runs a configurable retention sweep over `demand_signals` (hard-delete past a window), on a slow ticker + once at startup.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

[ADR-0034](./0034-demand-signals-for-concierge-gap-awareness.md) introduced `demand_signals` and flagged, as a deliberate follow-up, that a **redaction/retention policy is required before production**. PR4 closed the *redaction* half — `query_text` is PII-masked at write. This ADR closes the *retention* half.

Demand signals are **observational telemetry about Partners' unmet needs**. Even with PII masked, retaining them indefinitely is a data-minimisation problem (the planning doc's EU-AI-Act / GDPR data-protection note, FR74–76 territory): the longer raw demand text lives, the larger the exposure for no added product value — gap reports and suggestions care about *recent, recurring* demand, not years of history.

So: signals need a bounded lifetime, and something must enforce it.

## Decision

1. **`demand_signals` rows have a bounded lifetime and are hard-deleted past it.** Default window **90 days**, configurable via `DEMAND_RETENTION_DAYS`. `<= 0` disables retention (keep forever) — an explicit opt-out for environments that want it.
2. **The logger owns the sweep.** The logger is already the sole writer of `demand_signals` (it drains `demand.unmatched` into the table), so it owns the table's full lifecycle. No new service, no external scheduler.
3. **Sweep cadence is a slow ticker** (`DEMAND_RETENTION_SWEEP_SECONDS`, default 3600) **plus one sweep at startup** so a freshly-booted logger enforces the policy immediately. A failed sweep is logged, not fatal — it retries next tick.
4. **Hard delete, not anonymise.** PII is already minimised at write (ADR-0034 / PR4); retention is about *not hoarding* demand data, so the row is removed outright. Deletion keys off `occurred_at` (when the demand happened), not `recorded_at`.

## Consequences

- **Closes ADR-0034's retention follow-up.** Together, write-time redaction (PR4) + bounded retention (this) give demand signals a defensible data-protection posture for production.
- **Gap reports / suggestions are implicitly windowed** to the retention horizon. That's acceptable — both already favour recent, recurring demand, and FR24's `?since` can narrow further. A report can never show demand older than the retention window.
- **Operational:** retention is in-process (no `pg_cron`, no cron container). The trade-off is that retention only runs while the logger runs; an offline logger pauses enforcement (re-enforced at next startup). Acceptable — the logger is a core always-on consumer.
- **No schema change.** Pure delete-by-age over the existing table.
- **Not a full data-subject-deletion mechanism.** FR74/FR76 (withdraw / delete a *specific* Partner's data on request) remain a separate compliance workstream; this is blanket age-based minimisation only.

## Alternatives considered

- **Anonymise-in-place instead of delete.** Rejected — PII is already masked at write, so the residual value of an aged, anonymised demand row is ~nil; deleting it is simpler and minimises more.
- **A dedicated cleanup service / `pg_cron` / cron container.** Rejected — adds infra and a second owner of `demand_signals` for a single periodic DELETE the logger can do in-process.
- **Partition `demand_signals` by month and drop old partitions.** Reasonable at high volume, rejected as premature — demand volume is low; a windowed DELETE is sufficient and far simpler. Revisit if volume warrants.

## References

- [ADR-0034 — Demand signals for Concierge gap awareness](./0034-demand-signals-for-concierge-gap-awareness.md) — this closes its retention follow-up
- [ADR-0012 — Postgres outbox event substrate](./0012-postgres-outbox-event-substrate.md) — the logger's role
- Planning: data-protection track (FR74–76) — the broader, separate compliance concern
