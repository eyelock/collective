# ADR-0059: Forum thread participation feed + per-Partner mute

**Status:** Accepted
**Implementation:** Implemented — Phase 4 Track B Step 2 (dashboard): participation feed (`services/gateway/forum_store.go::ListParticipatingDiscussions`) + per-Partner mute (migration `20260526150345_muted_discussions`).
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

The Phase 4 dashboard surfaces "what your collective has been up to". Beyond the Partner's queue and the identity-moment threads (their agents' answers — ADR-0058), it needs to show the **forum threads the Partner is actually involved in**, with a way to **mute** ones they no longer care about.

Two gaps in the existing forums domain (ADR-0050/0051):

1. **No participation read.** `/v1/forums/{id}` lists a forum's discussions, but nothing returns "the threads *I've* taken part in" across forums. The dashboard "your threads" card and Track B Step 5's "Inbox broadening — threads you're in" both need exactly this.
2. **No mute.** Notifications fan out to every recipient of a `discussion.message` event (followers, participants, @mentions) with no per-Partner opt-out.

## Decision

### 1. Participation read

A new `forumStore.ListParticipatingDiscussions(collectiveID, partnerID)` — discussions where the partner `started_by` the thread **or** authored at least one `discussion_messages` row, distinct, ordered by `last_activity_at DESC`, limit 20, **excluding the partner's muted threads** (`NOT EXISTS` against `muted_discussions`). Exposed as `GET /v1/me/discussions`. Built once here, reused by Step 5's inbox broadening.

"Involved in" = started or posted (a concrete, queryable definition). @mention-only-but-never-replied threads are deliberately **not** included here — they belong to the inbox's mention surface, not the participation feed.

### 2. Mute = hide **and** silence

A `muted_discussions (collective_id, partner_id, discussion_id, muted_at)` table, PK `(partner_id, discussion_id)`, `ON DELETE CASCADE` from discussions. Muting:

- **Hides** the thread from the participation feed (the read excludes it, §1).
- **Silences** its notifications. The notifier's discussion projection (`projectDiscussionsOnce`) guards its notification insert with `WHERE NOT EXISTS (SELECT 1 FROM muted_discussions …)`. Because channel fan-out already gates on `RowsAffected > 0`, a muted recipient gets **neither** a notification row **nor** a channel delivery — atomically, in the same insert. This includes @mentions *within* a muted thread (Slack-style mute).

`POST /v1/discussions/{id}/mute` and `/unmute` toggle the row (insert `ON CONFLICT DO NOTHING` / delete). The web proxies these and re-renders the "your threads" card so a muted thread drops out immediately (htmx swap).

### 3. Why the notifier reads the mute table directly

The notifier is otherwise a "dumb feed projection" that never touches domain tables. Muting is the one exception, and it's justified: the mute decision is inherently per-recipient and must be applied at fan-out time. Folding it into the insert's `WHERE NOT EXISTS` keeps it a single statement — no extra round-trip, no new pre-fetch pass, and idempotency via the existing unique index is untouched.

## Consequences

- **The dashboard shows real thread involvement**, and a Partner can quiet a noisy thread completely — feed and notifications both.
- **Reused, not rebuilt.** Step 5 (inbox broadening) consumes the same `/v1/me/discussions` read and mute endpoints.
- **Mute is retroactive and forward.** Muting suppresses *future* notifications for the thread; notifications already created stay (they're historical). The feed exclusion is immediate.
- **Unmute restores** both surfaces — the row is deleted, future notifications resume, the thread returns to the feed.
- **A muted thread can still be opened directly** (the discussion page is unaffected) — mute is about feeds and notifications, not access.
