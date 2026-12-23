# Tutorial 48: Archived-forum retention (ADR-0090)

[Tutorial 30](./discussion-forums.md) archives a forum instead of deleting it — the room leaves every list and read path but keeps its full audit trail. This tutorial covers the other half of that story: archives don't live forever either. The logger **hard-deletes** forums archived longer than a retention window, taking the whole discussion tree with them — the same bounded-lifetime posture [Tutorial 25](./demand-retention.md) gives demand signals.

The automated twin is [`tests/e2e/48-forum-retention.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/48-forum-retention.sh).

## Why

Forum Archive tab.

![Forum Archive tab](images/forum-retention-forum-archive.png)

An archived forum still holds member-authored message bodies. Once the collective has said "we're done with this room", keeping that content indefinitely is a storage-limitation problem — regular clean sweeps are the regulatory-friendly posture. Active forums are never touched; archiving is the explicit opt-in, and the window is the grace period.

## How it works

The **logger** runs a second retention sweep next to the demand one — same pattern ([ADR-0090](../architecture/adr/0090-archived-forum-retention-sweep.md)):

- a sweep runs **once at startup** and then on a slow ticker;
- it hard-deletes every forum with `archived_at` older than the window, in one
  transaction: discussions, messages, members, labels, mutes cascade; bindings
  and notification-feed rows are swept explicitly;
- a **task spawned from a doomed discussion is not deleted** — its source link
  clears and it becomes a standalone task again (the work outlives the room);
- a failed sweep is logged, not fatal — it retries next tick.

| Env | Default | Meaning |
|---|---|---|
| `FORUM_RETENTION_DAYS` | `180` | forums archived longer than this are hard-deleted. `<= 0` disables. |
| `FORUM_RETENTION_SWEEP_SECONDS` | `3600` | how often the sweep runs. |

In **dev and CI the sweep is set to 5s** so it's observable; production uses the hourly default. The default window is 180 days — archiving is a deliberate act whose point is the retained trail, so it gets half a year of grace.

## See it (T48.1–T48.5)

Seed an aged archived forum (200 days) with a discussion, a message, bindings, and a task spawned from the discussion — plus a freshly archived survivor — then wait one sweep cycle:

**Expected (T48.1–T48.3):** the aged forum, its discussion, messages, bindings, feed rows, and notifications are all gone after one cycle.

**Expected (T48.4):** the discussion-sourced task **survives** with `source_kind`/`source_id` cleared — it's a standalone task for its author and assignee now, with title, body, and comments intact.

**Expected (T48.5):** the freshly archived forum is untouched — the sweep only ever takes what's past the window.

## What's deliberately kept

- **Transition-log rows** (the engagement dial's audit trail) — ids and kind
  words only, no member content.
- **Usage and interaction records** — billing audit (ADR-0033).
- **Active and recently archived forums** — nothing inside the window is
  touched, ever.

## What's NOT here yet

A **per-collective retention window** (and a "never delete" opt-out). The
landing spot is a one-row-per-collective policy table like
`cost_distribution_policy`; until then the window is platform-wide.
