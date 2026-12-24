# ADR-0022: `notifications.subject_id` replaces `question_id`

## Status

Accepted — 2026-05-22

## Context

The Phase 1 `notifications` table was built around question-lifecycle events: `question_received`, `question_answered`. It had a column `question_id UUID` pointing at the source `questions.id`, plus a uniqueness invariant:

```sql
UNIQUE (recipient_partner, notification_type, question_id)
```

Wave 1 C3 introduces `review_threads` and a new family of notifications: `review_opened`, `review_turn`, `review_resolved`. These reference `review_threads.id`, not `questions.id`. Two options:

- **Add `review_thread_id` alongside `question_id`.** One column per event family; widens the table per future engagement level.
- **Rename `question_id` to a generic `subject_id`.** One column covers both (and any future engagement-level subject).

## Decision

**Rename `notifications.question_id` to `subject_id`.** Same UUID type, same nullable, same uniqueness invariant — just a name that covers more engagement levels:

```sql
UNIQUE (recipient_partner, notification_type, subject_id)
```

- For `question_received` / `question_answered`, `subject_id` references `questions.id`.
- For `review_opened` / `review_turn` / `review_resolved`, `subject_id` references `review_threads.id`.
- The recipient + type + subject triple is the idempotency key. Same notification can't be inserted twice.

Code paths updated:
- Notifier: `derivedNotification.QuestionID` → `SubjectID`; INSERT + ON CONFLICT clauses.
- Gateway: `NotificationView.QuestionID` → `SubjectID` (json tag `subject_id`).
- Tests + tutorial 8 markdown updated.

## Consequences

**Positive:**
- One column covers every engagement-level subject. Future levels (consultancy, hypothetical Phase 3 levels) just use it.
- Idempotency invariant is unchanged — same uniqueness guarantee, broader applicability.
- Tutorial 8's mental model (`(recipient, type, subject_id)` is the key) is now accurate for both questions and reviews.

**Negative:**
- One-time rename touched the schema, the notifier, the gateway, the E2E script, and the tutorial markdown — 6 files in one commit. Worth it for the cleaner long-term shape.
- Reading the column doesn't tell you *what kind* of subject without checking `notification_type` first. That's already how the consumer reasoned about it; the type column was always the discriminator.

## Alternatives considered

- **Add `review_thread_id` alongside `question_id`.** One column per engagement family; widens with every new level. Rejected — premature polymorphism gets worse over time.
- **Use a polymorphic association table.** Cleaner in theory; doubles the joins; not justified at this scale.
- **Keep `question_id` and let it sometimes hold a review_thread_id.** Lies about the contract. Rejected.

## References

- [`tools/migrate/migrations/00001_baseline.sql`](../../../tools/migrate/migrations/00001_baseline.sql) — notifications.subject_id
- [`services/notifier/main.go`](../../../services/notifier/main.go), [`services/gateway/main.go`](../../../services/gateway/main.go)
- ADR-0020 (review engagement level)
