# ADR-0173 — Discussion backward pagination coexists with the live-poll cursor via a separate axis

**Status:** Accepted
**Date:** 2026-07-10
**Follows:** [ADR-0139](0139-list-pagination-link-header-standard.md) (list pagination standard), [ADR-0141](0141-forum-live-updates-outbox-signalled-sse.md) (forum live updates)
**Relates:** #597 (pagination rollout epic), #601 (this slice)

---

## Context

`services/web/handlers_forums.go`'s discussion thread page fetched `/v1/discussions/{id}` with no bound on the initial load — a long-running thread returned every message ever posted. The live-update poll (`?since=<cursor>`, ADR-0141) already handles *new* messages correctly; the gap was the *initial* read and any *older* history.

Naively bolting a "Load more" link onto the existing forward live-poll cursor risks real breakage: cursor confusion between the forward (`since`, newer-messages) direction and a hypothetical backward (older-messages) direction, and UI jank if the two swaps fight over the same DOM region while a reader is mid-scroll. #601 asked for this reconciliation to be a deliberate design decision, not a mechanical copy of #598/#599's pattern (both single-direction, static lists).

## Decision

### 1. Two cursors, two directions, two triggers — never shared state

- **Forward (`?since=`)** — automatic (SSE ping or timed poll), appends to the bottom, drives `next_cursor`. Unchanged.
- **Backward (`?before=`)** — manual (a "Load older messages" click), prepends above the current messages, drives a new `prev_cursor` / `has_older` pair.

The two cursors never read or write each other's state. `ListMessages(ctx, discussionID, since, before string, limit int)` treats `since`/`before` as mutually exclusive branches of one function, not a single blended cursor — there is no code path where advancing one accidentally rewinds or double-reads the other. This directly answers #601's "does the live-poll need to pause while scrolled up reading older messages" question: **no** — the two operate on disjoint parts of the DOM (`#load-older` at the top, `#live-poller`'s OOB swap at the bottom) and disjoint server-side reads.

### 2. The initial load reuses the backward-mode query, capped

Absent both `since` and `before` (today's default request), `ListMessages` takes the backward branch with `before=""` (no upper bound) — i.e. "the most recent `discussionPageSize` messages," never the whole thread. This closes the original unbounded-load gap as a side effect of the backward-mode implementation, not a separate cap check.

`discussionPageSize = 50` (`services/gateway/forums.go`). The forward live-poll path stays uncapped — it's naturally small (only what's posted since the last poll), and capping it would risk silently dropping messages the client's `next_cursor` had already advanced past.

### 3. Fetch limit+1, trim, reverse — the same trick used everywhere else in the pagination rollout

Backward mode fetches `LIMIT discussionPageSize+1` rows `ORDER BY posted_at DESC` (mirroring `admin_http.go`/`contractor_cards.go`'s pattern from #598/#600), trims the tail if the extra row came back (`hasOlder = true`), then reverses to the codebase's existing ascending-order convention before returning — so `discussionMessageView` callers never need to know which mode produced the slice.

### 4. Scroll-position anchoring is a real, separate problem — solved with one small, explicit fix

Appending below the viewport (the existing live-poll case) never moves what's on screen. Prepending above it does — the browser has no built-in scroll anchor for htmx's `hx-swap="outerHTML"` in this direction. A ~10-line script (`discussion_detail.html`) captures `document.documentElement.scrollHeight` on `htmx:beforeRequest` for the "Load older" trigger specifically (`.col-scroll-anchor` class marker) and shifts `scrollTop` by the height delta on `htmx:afterSwap`. This is the one piece of real, novel client-side complexity #601 anticipated; it's scoped to exactly the trigger that needs it, not a generic scroll-restoration library.

### 5. Forums list gets a defensive cap, not pagination

`ListForums` (`/v1/forums`) was also unbounded, but forums are admin-created channels — a small, domain-bounded list (CONTRIBUTING.md's "Web UI consumption pattern"), not a firehose. `forumListCap = 200` closes the gap without building pagination UI for a collection that isn't expected to need it. `ListDiscussions` (a forum's thread list) already had `LIMIT 200` — audited, found already correct, no change needed.

## Consequences

- No change to the wire contract for the forward live-poll path — `next_cursor`/`live_poll_seconds` behavior is identical to ADR-0141 as shipped.
- `discussionDetail`'s JSON response gains `prev_cursor`/`has_older`, additive fields existing consumers (the CLI, if any; MCP tools) can ignore.
- A discussion thread's initial page load is now bounded (`discussionPageSize`) rather than proportional to the thread's total history — the original unbounded-load risk this issue exists to close.
- `services/web/templates/partials/discussion_live.html` gains `load_older_control`/`discussion_older_fragment`, reusing the existing `discussion_message` partial — no new message-rendering code path to keep in sync.

## Alternatives considered

- **Cap-only, no backward pagination** (the issue's own suggested "smaller, safer" default) — rejected in favor of full bidirectional pagination for UX completeness with #598–#600's numbered-pager pattern elsewhere in the epic, accepting the added scroll-anchor complexity as a bounded, one-time cost.
- **A single blended cursor** (one query param serving both directions, sign or a flag indicating direction) — rejected: conflates two genuinely different read shapes (bounded-count-from-an-edge vs. everything-since-a-point) behind one parameter, the exact "cursor confusion" #601 warned against.
- **Full ADR-0139 `Link`-header treatment** (bare array + `Link: rel="prev"`) — rejected: this endpoint's envelope (`discussionDetail`) already carries a bespoke shape (`next_cursor`, `live_poll_seconds`) predating ADR-0139 and specific to the live-poll mechanism; extending that existing shape with `prev_cursor`/`has_older` is a smaller, more consistent diff than migrating the whole endpoint to a different response convention mid-slice.
