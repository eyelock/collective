# ADR-0078: Ask conversations — a read-side grouping lens over stamped turns

**Status:** Accepted
**Implementation:** Implemented — `conversation_id` projected from the ask payload (`services/notifier/projection.go`); `/collab/conversation/{id}` (`services/web/handlers_conversation.go`); `ask_conversation_answered` conversation-level dedupe.
**Date:** 2026-06-05
**Builds on:** ADR-0058 (one-shot dispatch), ADR-0073 (lenses over one stream), ADR-0074 (asks are collaborations)
**Superseded by:** —

## Context

A targeted drawer conversation (or a front-door chat that brokers to an agent) sends each
turn as its own one-shot ask (ADR-0058 §4 — prior turns fold into the prompt so the agent
has context). Under ADR-0074 every ask is a collaboration, so a five-turn conversation
becomes five near-identically-titled stream rows on both parties' dashboards. The
conversation exists in the drawer; its record is fragmented.

Two honest shapes were considered. **Thread-at-write** — later turns append to the first
ask's collaboration the way review turns do — gives one row natively but amends ask
semantics that ADR-0074 states and the C4 freeze scoping leans on ("re-asking creates a
new interaction"). **Lens-at-read** keeps every turn a separate ask and groups at render.

## Decision

**Lens now, thread later.** Turns stay separate asks; a stamped key makes the lens exact
rather than heuristic:

- A **conversation_id** (UUID) is minted by the surface that owns the conversation: the
  web drawer per targeted conversation (session-held; reset on retarget or Clear), and
  the front-door chat per panel session (injected by the concierge into the asks its tool
  layer brokers). It travels **inside the ask request payload** — the logger projects
  request_payload; top-level outbox envelope fields are dropped (the standing constraint).
- The **unified stream collapses** asks sharing a conversation_id into one row: first
  turn's title, turn count, last activity, latest status — deepest-rung-wins when members
  have graduated. Unstamped asks (CLI, channels, history) render as today; no retroactive
  or time-window grouping.
- **GET /collab/conversation/{id}** stitches the conversation chronologically into one
  thread page, party-guarded as ask pages are.
- **Owner notifications collapse to the conversation**: ask_answered dedupes on the
  conversation_id when present; later answers re-mark the one notification unseen and
  bump it. One living notification per conversation.
- Graduation continues to act on individual asks.

## Alternatives considered

- **Thread-at-write (deepen-in-place)** — rejected *now* (semantic amendment, larger blast
  radius), and **recorded as the intended future shape**: when the C7 parties dial reopens
  the collaboration model, write the superseding ADR and thread conversations natively.
  The stamped key is the migration path.
- **Heuristic grouping** (same caller+agent within a time window) — rejected: false merges,
  ambiguous titles, no stable key for notifications or a conversation page.

## Consequences

- Every surface that wants conversation-awareness reads one key; the data stays per-ask,
  so billing, metering, freeze enforcement, and analytics are untouched.
- The drawer and the front door produce the same shape — a conversation looks like a
  conversation regardless of entry point.
- Pre-lens asks stay split; the lens applies from stamping onward.

## Implementation notes (living)

- **Stamping points.** Web drawer: `services/web/handlers_concierge.go` mints a
  `conversation_id` per targeted conversation, held on `session.ConciergeConversation`
  alongside `ConciergeTarget`; reset on `@mention` retarget and on Clear; stamped into the
  `/v1/broker` payload (`buildConciergeRequest`) for every targeted turn. Front door: the
  web chat panel passes `session.ConciergeConversation` on the `/v1/chat` request; the
  concierge (`services/concierge/src/index.ts` -> `runChatLoop` in `src/chat.ts`) injects it
  **server-side** into the `payload` of every `interact` tool call it dispatches (after the
  model emits the tool_use block, so the grouping does not depend on the LLM choosing to
  pass it), and the `interact` tool in `adapters/mcp-tools/src/tools_brokerage.ts` forwards
  the whole payload — `conversation_id` rides inside it — to `/v1/broker`.
- **Payload shape.** `payload.conversation_id` (a UUID string). The gateway writes
  `request_payload: req.Payload` verbatim into the outbox event (`emitOutbox`,
  `services/gateway/main.go`); the logger projects it into `interactions.request_payload`.
  This is exactly the constraint the design names — the key must ride INSIDE the payload,
  not as a top-level envelope field.
- **Lens query.** `interactions_store.go` extracts `conversation_id` from
  `request_payload` into the view (`extractConversationID`). The web stream (`collab.go`
  `streamForMe` and `collab_context.go` `collabsBetween`) collapses ask rows sharing a
  `conversation_id` via `groupAskConversations`: keep the first turn's title, count the
  turns, take the latest activity/status, point the row at `/collab/conversation/{id}`.
  Ungrouped asks (no id) are untouched.
- **Stitched page.** `GET /collab/conversation/{id}` (`handlers_conversation.go`) fetches
  the conversation's asks via the gateway `GET /v1/conversations/{id}` (a new read keyed on
  `request_payload ->> 'conversation_id'`, party-guarded: caller or owner of any turn,
  404 otherwise per NFR10) and renders them chronologically with the existing ask thread
  idioms.
- **Notifier conflict handling (chosen).** For `ask_answered`, the subject becomes the
  `conversation_id` when the ask carries one (ask outbox_id otherwise). A new notification
  type `ask_conversation_answered` is emitted for the conversation case so the deep link
  routes unambiguously to `/collab/conversation/{id}` (DeepLink and the web template branch
  on type, and cannot otherwise tell a conversation-id subject from an ask-id subject). The
  INSERT for this type uses `ON CONFLICT (recipient, type, subject) WHERE seen_at IS NULL DO
  UPDATE` to re-mark the notification unseen (`seen_at = NULL`), bump `created_at`, and refresh
  the preview to the latest turn. The conflict arbiter matches
  by `(recipient, type, subject)`, so even AFTER the owner has read the notification a later
  turn revives that same row (rather than creating a second) — exactly one living (unseen)
  notification per conversation at all times. `insertNotification` returns whether this was a
  true first insert (`RETURNING (xmax = 0)`); `fanOutChannelDeliveries` runs only on a true
  insert, so a bump/revive does NOT re-fan-out — at most one email/Slack per conversation,
  never per turn or per revival. `ask_answered` (single-turn, no conversation) is byte-identical
  to before.
