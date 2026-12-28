# ADR-0195 — A cancelled interaction is recorded with the usage it had

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-12-28
**Supersedes:** ADR-0064 **in part** — what the gateway records when a request is cancelled (the Cancellation section). The task tools, the task states and `tasks/cancel` aborting the upstream call stand.
**Superseded by:** —

---

## Context

ADR-0064 decided that the gateway writes no outbox event for a cancelled request. A run that is cancelled part way can already have made model calls that the collective pays for, so writing nothing leaves that spend out of the record and the usage ledger.

## Decision

When the caller of `POST /v1/interactions` leaves while an agent is running, or the caller of a Concierge confirmation does, the run stops and is still recorded.

1. **The status is `cancelled`.** It is written as an `interaction.executed` event. Running out of time is not a cancellation.
2. **Finished model calls are metered**, one `llm.usage` event each.
3. **A call whose token counts never arrive is not metered or estimated.** This covers the call under way, and a partner-hosted runtime, which reports usage only with its answer.

## Consequences

- The record is written on a context that outlives the request, with its own time limit.
- Metered usage can be lower than the vendor's bill by the call that was dropped.
- An approval-gated run whose approver leaves is not covered by this decision.

## Alternatives considered

**Keep writing nothing.** Spend on finished calls stays invisible. Rejected.

**Estimate the dropped call.** The ledger would hold figures no vendor reported. Rejected.
