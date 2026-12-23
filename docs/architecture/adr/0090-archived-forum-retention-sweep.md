# ADR-0090: Archived-forum retention sweep — soft delete, then a real one

**Status:** Accepted
**Implementation:** Shipped with this ADR
**Date:** 2026-06-06
**Builds on:** ADR-0035 (the retention-sweep pattern: logger-owned, env-configured, startup + ticker), ADR-0086 (forum archive is a soft delete), ADR-0073/0087 (task anchors; the source pair), ADR-0014 (tenant isolation)

## Context

Forum archive (ADR-0086 era) is deliberately a soft delete: `archived_at` takes
the row out of every read path while keeping the full audit trail. That was the
right first half — the stated second half is "repeat clean sweeps at regular
intervals for any regulatory rules". An archived forum holds member-authored
message bodies indefinitely; GDPR-style storage-limitation expectations want a
bounded lifetime once the collective has said "we're done with this room".

The platform already has exactly one pattern for this: the demand-signal
retention sweep (ADR-0035) — logger-owned, environment-configured window and
cadence, one sweep at startup then a slow ticker, errors logged and retried
next tick. This ADR is that pattern's second tenant.

## Decision

### 1. The logger owns a second sweep

`FORUM_RETENTION_DAYS` (default **180**; `<= 0` disables) and
`FORUM_RETENTION_SWEEP_SECONDS` (default 3600; dev/CI 5) configure a sweep that
hard-deletes every forum with `archived_at` older than the window, with its
discussions, messages, members, labels, mutes, bindings, and notification-feed
projections. 180 rather than demand's 90: archiving is a deliberate act whose
point is the retained audit trail — half a year of grace before the real
delete, configurable for stricter regimes.

The sweep is platform-wide, like ADR-0035's: retention is operator policy, not
a request path, so ADR-0014's per-request tenancy rules don't apply — each
doomed forum row carries its own `collective_id` and the cut is per-row. A
**per-collective override is deferred**; its named landing spot is a
`cost_distribution_policy`-style one-row-per-collective table (e.g.
`forum_retention_policy`), owned by the logger that reads it.

### 2. One transaction, explicit order

The schema cascades what it can: `forums` → `discussions` (+ `discussion_members`)
→ `discussion_messages` → `discussion_labels` / `muted_discussions`. Four
references carry no FK and are handled explicitly, in one transaction per sweep:

| Reference | Treatment |
|---|---|
| `tickets` with `source_kind='discussion'` on a doomed discussion | **source pair cleared** → the task dissolves to standalone |
| `discussion_message_events` (logger projection, carries message previews) | deleted |
| `notifications` whose `subject_id` is a doomed discussion | deleted |
| `discussion_bindings` (polymorphic scope: forum or discussion) | deleted for both scopes |

**Why tasks dissolve rather than die or dangle:** under ADR-0087 a
source-anchored task admits only the source's parties — with the discussion
gone the resolver answers "found=false, admits no one", permanently locking the
task for everyone including its author. Deleting the task would destroy work
that outlives the room it was filed from. Clearing the pair returns it to the
standalone rule (author + assignee, ADR-0073's reflexive collaboration) — the
work survives, the dead anchor doesn't.

**Deliberately kept:** `collaboration_transitions` rows whose from/to is a
swept discussion — the dial's audit log carries ids and kind words, no member
content; a retention sweep is about personal data, not about erasing that the
ladder was climbed. Usage/interaction records likewise stay (billing audit,
ADR-0033). `store_bindings` need no treatment: discussions were never a
bindable context kind (ADR-0084/0087).

### 3. The e2e shape

Chapter 48 seeds one forum archived beyond the window and one inside it,
asserts only the fresh one at seed time (the aged row is sweep-bait the CI
sweep may legally delete between INSERT and COUNT), sleeps
one sweep cycle, then asserts: aged forum + its discussion/message/binding/
feed rows gone, discussion-sourced task now standalone, fresh archived forum
untouched.

## Consequences

- Archived forums stop being forever: member content has a bounded,
  configurable lifetime after archive; active forums are never touched.
- A discussion-sourced task on a swept forum quietly becomes a standalone task
  for its author/assignee — visible again, with its title/body/comments intact.
- The logger gains a second retention goroutine with the same shutdown story
  (ctx cancellation); a third tenant of the pattern should probably extract a
  shared helper rather than copy again.
- Per-collective retention windows (and a "never delete" opt-out) remain open,
  with the policy-table landing spot named above.
