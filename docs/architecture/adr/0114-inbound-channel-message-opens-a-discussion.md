# ADR-0114 — An inbound channel message opens a new discussion

**Status:** Accepted  
**Date:** 2026-06-20  
**Builds on:** ADR-0066 (spine-and-adapter inbound path), ADR-0050 (discussion forums + the binding/anchor model), ADR-0051 (forum participants)

---

## Context

A forum can be bound to an external channel two ways (ADR-0050/0066):

- a **forum-scoped** binding (`scope_type='forum'`) whose `external_ref` is the
  bare container — for Slack, the channel id (e.g. `C0000000001`). This is the
  picker's shape: "this forum mirrors to that channel".
- a **discussion-scoped** anchor binding (`scope_type='discussion'`) whose
  `external_ref` is `channel:ts` — the thread anchor a specific discussion
  mirrors into. These are **materialised lazily by the outbound fanout**
  (`binding_fanout.go`) the first time a discussion is posted out: the first
  mirror lands flat in the channel and its `channel:ts` is written back as the
  discussion's anchor.

Inbound resolution (`discussionSpineWriter.AppendStub`) only ever matched
**discussion-scoped** bindings via `ResolveDiscussionBindingByExternalRef`. So
inbound worked in exactly one direction: a reply to an already-mirrored thread
resolved to its anchor and appended. A **top-level** message typed straight into
the channel — `thread_ts` empty, so the dispatcher's `ThreadRef` is
`channel:own_ts` — matched no discussion anchor (none had been materialised for
it), and `AppendStub` logged `inbound: no binding for external thread` and
**dropped it**.

The net effect, dogfooding: you could only talk to Collective from Slack by
replying under a message Collective had already posted. Starting a thread from
the channel side went into the void. The forum→channel binding the operator set
up was a one-way mirror.

## Decision

When an inbound message resolves to **no discussion binding** but a
**forum-scoped** binding exists for that channel, and the message is
**top-level**, open a new discussion in that forum, materialise its anchor, and
append the message — preserving external authorship and **without echoing back
to the source channel**.

Concretely, three additions in `services/gateway`:

1. **`ResolveForumBindingByExternalRef`** (`inbound_resolver.go`) — the
   channel-ingest counterpart to `ResolveDiscussionBindingByExternalRef`. Strips
   the `:ts` suffix to the bare channel and looks up the `scope_type='forum'`
   binding, returning `(forumID, partner_integration_id)`.

2. **`CreateDiscussionShell`** (`forum_store.go`) — inserts **only** the
   `discussions` row, with no synthetic first message. (`StartDiscussion` writes
   an owner-authored first message; we don't want that — the inbound message
   itself is the first message, and it must keep its external author.)

3. **`openDiscussionFromInbound`** (`spine_writers.go`) — invoked from the
   existing `discussionID == ""` branch of `AppendStub`, *before* the
   warn-and-drop. It gates to top-level, resolves the forum binding, picks
   `started_by`, creates the shell, materialises the anchor, and returns the new
   id so the message falls through to the **existing** append path.

### Top-level gate

A reply to an *untracked* thread must still drop — not spawn a discussion. The
slack dispatcher sets `ThreadRef = channel:anchorTS`, where `anchorTS` is the
message's own `ts` for a top-level post but the parent's `ts` for a reply. So a
message is top-level iff `ThreadRef == channel + ":" + MessageRef`. This gate is
also what makes the change **safe for the other adapters** that share
`AppendStub`: github-discussions (`owner/repo/number` + `discussion:D_id`) and
email refs don't take the `channel:ts` shape, fail the gate, and degrade to
today's drop rather than misbehaving. Slack is the only adapter that ingests
top-level today; the others are guarded, not enabled.

### `started_by`

`discussions.started_by` is `NOT NULL REFERENCES partners(id)`, but an inbound
author is frequently unmapped (no `channels` row). We attribute the discussion
to the mapped Partner when there is one, else fall back to the forum's
`created_by` (always present). The **message** keeps its own external author via
the unchanged append path (the `one_author` CHECK accepts external-only
authorship — ADR-0066), so the unmapped handle is never lost; only the
thread-owner column borrows the forum owner.

### Loop / echo safety

This is the load-bearing constraint. All writes go through **store-level**
methods — `CreateDiscussionShell` plus the existing `forums.PostMessage` the
reply path already uses. We deliberately **do not** route through
`postForumMessage` / `mirrorDiscussionViaBindings`, which is the *outbound*
fanout and would post the just-ingested message straight back into the same
Slack channel as a duplicate. The anchor binding is materialised with
`is_primary=false` so the forum's primary binding is untouched, mirroring the
fanout's own `CreateDiscussionBinding` call shape. The existing echo-suppression
guard at the head of `AppendStub` is unchanged.

## Consequences

- A top-level Slack message in a forum-bound channel now opens a discussion in
  that forum; replies in that Slack thread append to it (the materialised anchor
  resolves them), and posts from the Collective side still mirror out as before.
  The mirror is now genuinely bidirectional.
- `inbound_resolver.go` joins the ADR-0030/0036 E2E-owned SQL seams in both
  diff-cover exclude lists (the new resolver is a pure pgx query, unit-untestable
  without a DB; its behaviour is covered by the live inbound E2E). The
  decision logic — the top-level gate, the forum-binding fallback, the
  store-only write path, anchor non-primary — is fully unit-tested at the
  `AppendStub` seam with fakes.
- Other Discussion adapters are guarded, not enabled: extending channel-ingest
  to github-discussions/email is a follow-up that must define each adapter's
  "top-level" signal explicitly rather than rely on the Slack `channel:ts` shape.
- A channel with no forum binding, and any reply to an untracked thread, drop
  exactly as before — the change is additive at the previously-dead branch.
