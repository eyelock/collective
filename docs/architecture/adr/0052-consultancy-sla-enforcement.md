# ADR-0052: Consultancy SLA enforcement — per-turn response clock + breach events

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

ADR-0044 shipped the consultancy engagement level and **explicitly deferred** structured/enforced SLA: it stored `sla_note` as free text — displayed, never enforced. This ADR turns that into a real, enforced SLA with breach detection. It is a follow-up to ADR-0044, not a change to it.

The shape was chosen in design discussion:

- **Per-turn response clock** (chess-clock) — not a single first-response or resolution deadline. After acceptance, the clock always runs on **whoever owes the next turn** (the participant who is *not* the author of the last activity), measured from the last activity. The very first turn is owed by the **provider**, clocked from acceptance.
- **Breach is a non-terminal, recurring event** — a party can breach, reply late (recovering), then breach again on a later turn. Recorded in a **breach-events log**, not a status flag and not a state transition.
- **Both parties are notified** on each breach: the owing party gets a nudge, the waiting party gets an accountability signal.

## Decision

### 1. Opt-in per-engagement window

Add a nullable **`sla_response_window INTERVAL`** column to `consultancy_engagements`. The provider sets it at propose time as a duration string (e.g. `"48h"`), validated and stored as an INTERVAL. `NULL` ⇒ **no SLA enforcement** for that engagement (preserves ADR-0044 behaviour). The free-text `sla_note` stays for human description. Testable: the window is engagement data, so an E2E proposes `"2s"`.

### 2. The clock

For an `accepted` engagement with a window set, the **owing party** is the participant who is *not* the last actor:

- last actor = author of the latest `consultancy_turn`, or — if there are no turns yet — the **client** (who performed the last activity, acceptance). So before any turn the provider owes the first turn.
- The deadline is `last_activity_at + sla_response_window`. `last_activity_at` is already bumped on accept and on every turn, so it is the single clock origin. A new turn advances it → a fresh clock for the other party. Resolving (status ≠ `accepted`) stops the clock.

### 3. Breach-events log

```sql
CREATE TABLE consultancy_sla_breaches (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID NOT NULL REFERENCES collectives(id),
  engagement_id   UUID NOT NULL REFERENCES consultancy_engagements(id) ON DELETE CASCADE,
  owing_partner   UUID NOT NULL REFERENCES partners(id),   -- who was late
  waiting_partner UUID NOT NULL REFERENCES partners(id),   -- who was owed the turn
  due_at          TIMESTAMPTZ NOT NULL,                    -- last_activity_at + window
  detected_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (engagement_id, due_at)                           -- one breach per overdue period
);
```

`due_at` is deterministic from `last_activity_at`, so re-running the sweep over the same overdue period is idempotent via the `UNIQUE` constraint; a new turn changes `last_activity_at` → a new `due_at` → a new breach is possible (recover-then-rebreach).

### 4. Detection — a notifier sweep on the expiry tick

The notifier already runs a 60s expiry ticker (review-thread + consultancy-proposal expiry). A sibling **`detectSLABreaches`** runs on the same tick. Unlike the silent expiry sweeps, breach detection **emits notifications**: for each newly-inserted breach row it writes two `notifications` (and fans them out to channels like every other notification):

- to `owing_partner` — type **`consultancy_sla_overdue`** ("you're overdue responding on …")
- to `waiting_partner` — type **`consultancy_sla_breached`** ("… missed the agreed response window")

`subject_id` is the **breach row id** (not the engagement id), so repeated breaches on one engagement each notify rather than being collapsed by the `(recipient, type, subject_id)` idempotency key. The breach is **non-terminal**: the engagement stays `accepted` and the conversation continues.

The expiry tick interval becomes env-configurable (**`EXPIRY_TICK_INTERVAL`**, default `60s`) so the E2E can detect within test time; this also makes the existing review/proposal expiry E2E-testable for the first time.

### 5. Surfaces

- **Gateway**: propose accepts `sla_response_window` (duration string) in the consultancy payload; the engagement summary + detail expose it; `GET /v1/consultancy/{id}` includes a `breaches` array.
- **CLI**: `collective consultancy propose … -sla-window 48h`.
- **Web**: propose form gains an SLA-window field; the detail page shows the window and any breach history.

## Alternatives considered

- **Status transition (`accepted → breached`).** Rejected in design — wrong for a chess clock; can't represent recover-then-rebreach, and a late reply shouldn't change engagement state.
- **Single first-response or resolution deadline.** Rejected — the per-turn clock is the faithful "responsiveness" model the SLA is meant to capture.
- **Transient derived flag (no table).** Lighter, but loses breach history and makes "one notification per breach event" awkward; the events log is the cleaner substrate.
- **Emit breaches as `interaction.executed` events** (via the outbox, projected by the notifier like turns). Rejected — a breach is a detected absence of action, not an interaction; it has no agent, caller, or turn. The sweep writes the breach row + notifications directly, mirroring the expiry sweeps that already live in the notifier.

## Consequences

- **Opt-in and backward-compatible.** Engagements with no window behave exactly as ADR-0044; nothing breaches unless a provider sets a window.
- **A new notification-producing path in the notifier** that isn't the outbox projection — but it sits beside the existing expiry sweeps and reuses `fanOutChannelDeliveries`, so channel parity holds.
- **`subject_id` on SLA notifications is a breach id, not an engagement id.** Notification consumers that assume subject = engagement/thread must treat these types specially (preview carries the engagement topic for context). Deep-linking breach notifications to the engagement is a follow-up.
- **Still advisory in spirit** — breach changes nothing about the engagement or compensation; it informs. Enforcement with teeth (auto-escalation, fee adjustment) remains deferred and would build on this log.

## References

- ADR-0044 (consultancy engagement level — the deferred SLA item this implements)
- ADR-0020 (review engagement level — the expiry-tick machinery reused here)
- ADR-0022 (`notifications.subject_id`), ADR-0030 (store seam), ADR-0036 (diff-coverage exclusions)
- `services/notifier/main.go` (`expireStaleThreads` / `expireStaleProposals` siblings), `services/gateway/consultancy.go`, Tutorial 33
