# ADR-0057 — Interaction History Deletion Requests (FR76)

**Status:** Accepted  
**Implementation:** Implemented — verified in the 2026-06 compliance closeout (fresh-partner walk + e2e 36). The worker's purge was extended to two downstream artefacts that postdate or escaped the original decision, honouring FR76's "all downstream consumers": notifications whose subject is one of the erased interactions (question/ask previews carry the caller's text; channel deliveries cascade) and the caller's `pending_interactions` approval-gate rows (ADR-0054 payloads)  
**Date:** 2026-05-26  
**Authors:** Maintainers  

## Context

FR76 (EU AI Act, Art. 22 / GDPR Art. 17 erasure right) requires that a Partner can request
deletion of their interaction history before the August 2026 compliance deadline. Three storage
artefacts accumulate per caller:

- `interactions` — the drained, structured record of every invocation the Partner made
- `outbox_events` — the write-ahead log entries that backed those interactions
- `usage_aggregates` — the meter's day-grain rollup derived from interactions

Before this decision, the platform offered no self-service erasure path; manual DB intervention was
the only option.

## Decision

**Self-service deletion requests via a registry-owned domain.**

1. A Partner submits a deletion request (`POST /v1/partners/{username}/deletion_requests`) scoped
   to `interaction_history`. The registry validates self-only access and records the request as
   `pending`.

2. A background worker in the registry (`runDeletionWorker`, polling every 3 s with `FOR UPDATE
   SKIP LOCKED` to be multi-instance safe) claims pending requests and processes them inside a
   transaction:
   - Counts interactions (for the `deleted_count` receipt)
   - Deletes `outbox_events` whose IDs appear in the caller's interactions
   - Deletes `interactions` where `caller_partner = partner_id`
   - Deletes `usage_aggregates` where `caller_partner = partner_id`
   - Marks the request `completed` or `failed`

3. Partners can check status via `GET /v1/partners/{username}/deletion_requests` and the web
   UI at `/privacy`.

## Alternatives considered

**Synchronous deletion at request time.** Simpler, but blocks the HTTP response while doing
potentially large deletes. Async processing with status feedback is more appropriate for a
compliance-critical operation.

**Soft-delete (mark-as-deleted flag).** More reversible, but GDPR Art. 17 requires genuine
erasure, not just hiding data.

**Separate eraser service.** Over-engineered at this scale. The registry already owns partner
data; a background goroutine inside it is consistent with how the notifier's sweep works.

## Consequences

- `interactions`, `outbox_events`, and `usage_aggregates` are hard-deleted. Derived data such as
  badge counts (recognition) and billing aggregates computed before the delete are not
  retroactively corrected — the delete removes the source rows, not historical summaries.
- Review threads, consultancy engagements, and forum discussion posts reference interactions by
  `outbox_id` but have no FK dependency; they survive the delete. The narrative record of
  multi-turn engagements is preserved; only the raw interaction projection is removed.
- `demand_signals` (unmatched-demand observations, ADR-0034) are not covered by this scope.
  They contain only query text and no PII beyond the `caller_partner` UUID; they are covered by
  demand-signal retention (ADR-0035).
- A `deletion_requests` table tracks state and provides the Partner with a receipt
  (`deleted_count`).

## Implementation

- `tools/migrate/migrations/00001_baseline.sql` — `deletion_requests` table (schema moved to goose, ADR-0053)  
- `services/registry/deletion_store.go` — store (Create, List, ClaimPending, MarkCompleted, MarkFailed)  
- `services/registry/deletion_requests.go` — HTTP handlers + `runDeletionWorker`  
- `services/web/handlers_privacy.go` — `/privacy` page + form POST  
- `services/web/templates/privacy.html` — standalone page; `templates/profile.html` — the discoverable Data & Privacy tab  
- `tests/e2e/36-interaction-deletion.sh` — automated E2E  
- `docs/feature-reference/interaction-deletion.md` — chapter 36
