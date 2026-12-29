# ADR-0197 — An approval is claimed before its run starts

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-12-29
**Builds on:** ADR-0054 (the approval gate), ADR-0196 (an approval is used up once its run starts)
**Supersedes:** ADR-0054 **in part** — the order of an approval (section 5) and its Atomicity point: the status changes before the run, and the event is written after it. The gate, its table, its endpoints and ownership stand.
**Superseded by:** —

---

## Context

An approved interaction stayed `pending_approval` until its run ended. During the run the owner could stop it or approve it again. The first decision saved won, and the run that lost was neither recorded nor metered, although its model calls had finished. Two approvals also ran the agent twice.

## Decision

1. **The gateway marks the interaction `approved` before it runs the agent**, in one guarded update. Only the request that made that change runs it.
2. **A stop or a second approval during the run is refused** with 409. A stop does not end a run.
3. **A run with no result five minutes after its approval is taken to be lost**, as when the gateway restarted during it. A periodic job records it with status `cancelled`, so the caller is told and can ask again. It is not run again.

No new status or column: an approved row with no `result_outbox_id` is a run under way.

## Consequences

- An owner cannot call back an approval. Ending a run that has started is the kill switch's job ([collective #53](https://github.com/eyelock/collective/issues/53)).
- The model calls a lost run had finished are not metered: they were only held by the process that died.
- A lost run is reported up to about six minutes after its approval.

## Alternatives considered

**A stop ends the run.** The stop can reach a gateway other than the one running the agent, so it needs a way to signal between them. Not part of this fix.

**Hold a database lock for the run and leave the row pending.** A restart would release it and the owner could approve again, but a tool the lost run used would act twice (ADR-0196), and each run would hold a connection.
