# ADR-0196 — An approved run or a forum reply cut short is recorded

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-12-28
**Supersedes:** —
**Superseded by:** —

---

## Context

ADR-0195 records a cancelled interaction with the usage it had, and leaves out an approval-gated run whose approver leaves. Two runs happen inside the request of someone who did not ask the agent directly: an approved interaction runs in the owner's approval request (ADR-0054), and an agent a forum post triggers runs in the poster's request (ADR-0051). When that person left, neither run was recorded or metered, the approval stayed pending, and a finished forum reply could be lost.

## Decision

Both are recorded as ADR-0195 records a direct interaction.

1. **An approval is used up once its run starts.** If the owner leaves during the run, the interaction becomes `approved` and its record has status `cancelled`. The original caller is told the run was cancelled and can ask again.
2. **A forum agent run the poster leaves is recorded as `cancelled`** at `discussion` level, and no reply is posted.
3. **A reply that has finished is saved, metered and mirrored**, whether or not the poster is still there.
4. **No new run starts for a poster who has left.**

## Consequences

- An owner who leaves cannot approve the same request again. The caller sends a new one.
- The other agents a forum post triggered do not answer it once its poster has left, and are not run later.

## Alternatives considered

**Return the interaction to `pending_approval`.** The owner could approve it again, but the model calls already made would be paid for twice and any tool the run used would act twice. A run that fails already uses up its approval. Rejected.

**Let the run finish after the person has left.** It spends more for someone who asked to stop, and a cancelled direct interaction stops (ADR-0195). Rejected.
