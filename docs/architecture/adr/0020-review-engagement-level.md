# ADR-0020: `review` engagement level (multi-turn, threaded)

## Status

Accepted — 2026-05-22

## Context

Phase 1 shipped four engagement-spectrum levels: `probe`, `assistant`, `question`, plus a placeholder `consultancy`. The `question` level is one-shot — ask, target answers, done. `consultancy` is the heavyweight (longer-running, paid, SLA, multi-turn) — Phase 3.

The gap: a goodwill but multi-turn shape. "Can we walk through this together?" — back-and-forth feedback that doesn't warrant a paid engagement but needs more than one round.

Two design options:
- Extend `question` to allow multiple turns. Conflates two distinct shapes; breaks the existing T7 contract.
- Add a new level.

## Decision

**Add `review` as a new engagement level** between `question` and `consultancy`.

| | `question` (Phase 1) | `review` (Phase 2 C3) | `consultancy` (Phase 3) |
|---|---|---|---|
| Turns | One-shot | Multi-turn (either party) | Multi-turn |
| Status | open → answered | open → resolved / expired | open → resolved |
| SLA | None | None | Yes |
| Compensation | None | None | Yes |
| Notifier | One per ask, one per answer | One per turn, to the other party | TBD Phase 3 |
| Metering | One interaction | One interaction per turn | TBD |

Schema: new `review_threads` + `review_turns` tables. CHECK constraint on `interactions.engagement_level` extended to allow `'review'`. Gateway routing in POST /v1/interact branches on payload.thread_id (missing → open thread, present → post turn).

Notifier: derives `review_opened`, `review_turn`, `review_resolved` events to the *other* party. Silent expiry tick flips threads `open → expired` after 30 days of inactivity (configurable via `REVIEW_EXPIRY` env).

Plus: consultancy "Coming soon" UI captures intent into `consultancy_intent` — Phase 3 scope informed by real demand rather than guesses.

## Consequences

**Positive:**
- The engagement spectrum becomes a real spectrum, not a binary "one-shot or paid."
- Each turn is a metered interaction → analytics work without special casing.
- ACL enforcement at thread-open; subsequent turns scoped to participants (ACL changes don't kill in-flight threads).
- Reviewing in Tutorial 13 walks the lifecycle end-to-end.

**Negative:**
- Two query shapes in `interactions` (`engagement_level='question'` vs `='review'`); some consumers need to handle both.
- The `notifications.question_id` column was renamed to `subject_id` to cover both — see ADR-0022.

## Alternatives considered

- **Extend `question` to multi-turn.** Conflates shapes; breaks T7's "one ask, one answer" assumption.
- **Build the full `consultancy` flow now.** Way too much scope for Phase 2; opens the SLA / billing / engagement-drift cans.
- **Skip the level entirely until Phase 3.** Loses the goodwill-multi-turn shape that's the obvious gap between question and consultancy.

## References

- [`services/gateway/review_wrapper.go`](../../../services/gateway/review_wrapper.go)
- [`tutorial/review-level.md`](../../feature-reference/review-level.md)
- ADR-0022 (subject_id rename)
