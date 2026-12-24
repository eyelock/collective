# ADR-0171 — A generic diff-card UI for confirm-gated Concierge tools

**Status:** Accepted
**Implementation:** Built alongside this ADR (issue #575)
**Date:** 2026-07-09
**Builds on:** ADR-0168 (concierge discovery consent gate — the confirm-card mechanism this ADR generalises beyond hand-offs), ADR-0170 §3 (`update_my_profile` — the propose/confirm pilot this ADR's UI replaces the model-narrated prose for; its "UX follow-up, not a new tool" note is what filed #575)

---

## Amendment — every action goes through a card

The Concierge's chat loop offers the model an explicit list of tools: reads,
the propose tools below, and four actions with an effect outside the
conversation (`interact`, `ask`, `answer`, `mark_seen`). `probe` is not on the
list, because it delivers the request text to each agent it checks.

- An action is never run by the model. The concierge holds the exact call
  (ten minutes, one use, only for the Partner it was shown to) and renders this
  card with the recipient and each value as plain text. Confirm runs the stored
  call through the ordinary route, so access and approval rules apply to it.
- The card is shown every time, including for your own agents, the
  collective's agents and an agent used earlier in the same conversation. This
  replaces ADR-0168's hand-off card and its exemptions in the chat loop.
- The model can propose a change but cannot confirm or discard one.
- A chat search that matches nothing is not recorded in the unmatched-demand
  report, which other members can read.
- Tool results, and earlier replies written by agents, reach the model inside
  `<untrusted-data-…>` tags whose name changes each turn, and the system prompt
  says their content is data rather than instructions.

## Context

ADR-0170 §3 built `update_my_profile` on a propose/confirm shape: a `patch`
call returns a diff and a short-lived `confirm_token`, and nothing writes
until a second call redeems that token. The tool's description told the
model to "ALWAYS show the diff to the Partner in the conversation and get
their explicit go-ahead" before confirming — but, exactly like the gap
ADR-0168 closed for agent hand-offs, that was aspirational, not structural.
The model narrates the diff and the go-ahead in prose it composes itself;
nothing stops it paraphrasing, dropping a field, or skipping straight to
confirm.

ADR-0168 had already solved this shape once for a different case (a
front-door hand-off to a stranger's agent): intercept the tool call
server-side before any model round-trip that could paraphrase it, and render
the platform's own structured card with real Confirm/Decline buttons wired
to a deterministic backend call. ADR-0170's own "Candidate backlog" section
named the fix explicitly and filed it as #575 rather than building it inline,
because the shape needed to be reusable — the backlog lists notification
preferences and workspace defaults as near-term tools that would want the
identical treatment, and neither should have to hand-roll its own confirm
surface.

## Decision

Generalise ADR-0168's confirm-card mechanism into a second, tool-agnostic
variant, rather than building a one-off for `update_my_profile`.

### 1. `ChatLoopResult` gains a `diffCard` case, generic on tool

`services/concierge/src/chat.ts`'s outcome union already had two cases (a
text reply, and ADR-0168's hand-off `confirmation`). It gains a third:

```ts
{ diffCard: { tool: string; title: string; fields: {name,from,to}[]; confirmToken: string } }
```

`tool` and `title` are what make this reusable — a future confirm-gated tool
adds one entry to a small registered set (`CONFIRM_GATED_PROPOSE_TOOLS`) and
one title, not a new outcome type, a new interception block, or a new pair of
endpoints.

### 2. Interception point: after the tool round-trip, before the model sees it

`runChatLoop` already executes the model's requested tool calls before
feeding results back for the next completion. The diff-card check runs
immediately after that round-trip completes and before `recordToolRound`
feeds anything back to the model: a completed call to a registered tool,
made with `patch` (not `confirm_token`), that succeeded and returned a
`{diff, confirm_token}` body, short-circuits the loop with the `diffCard`
outcome — no further model call happens, so the card is built entirely from
the tool's own JSON, never something the model could narrate around. An
empty diff (nothing actually changed) does **not** short-circuit — the model
continues and tells the Partner nothing changed, since there is nothing to
confirm.

### 3. Two new tool-agnostic concierge endpoints

`POST /v1/concierge/tool-confirm {tool, confirm_token}` and
`POST /v1/concierge/tool-discard {tool, confirm_token}` both validate `tool`
against the same registered set, open a short-lived MCP client, and call the
named tool directly — no model round-trip for either action. Confirm passes
`{confirm_token}` (the tool's existing write path). Discard passes
`{discard_token}` — a new second token-consuming argument every confirm-gated
propose tool is expected to accept alongside `confirm_token`, so a token can
be invalidated without triggering the tool's write. `update_my_profile`
implements this by calling `ProfileEditTokenStore.consume()` (idempotent —
the token is deleted whether or not it was found) and returning without
touching the registry.

### 4. Web renders one generic card partial, not a profile-specific one

`services/web/handlers_concierge.go` gains `parseConciergeDiffCard`, mirroring
`parseConciergeConfirmation`'s shape and fail-safe parsing. The rendered
partial is driven by `fields[]` (a table of name/from/to rows) rather than
anything profile-shaped, and its Confirm/Discard buttons post `{tool,
confirm_token}` via `hx-vals` to the two generic endpoints above — the same
markup will render a notification-preferences or workspace-defaults diff
without a template change.

### 5. The tool description drops the aspirational instruction

`update_my_profile`'s description no longer tells the model to show the diff
and get a go-ahead — that's now structural (§2 guarantees it), the same shift
ADR-0168 made for hand-offs. The description instead tells the model it
doesn't need to ask itself, since the platform already will.

## Consequences

- `update_my_profile`'s confirm/discard UX is no longer dependent on the
  model faithfully narrating a diff — the Partner sees the platform's own
  table of changes and acts on real buttons, matching ADR-0168's precedent.
- The next confirm-gated propose tool (ADR-0170's backlog: notification
  prefs, workspace defaults) reuses this mechanism by registering itself and
  a title — no new outcome type, endpoint pair, or template.
- Every confirm-gated propose tool now carries a second, symmetric
  `discard_token` argument alongside `confirm_token` — a small, consistent
  addition to the tool contract this ADR establishes as the expected shape,
  not a one-off for profile editing.
- `CONFIRM_GATED_PROPOSE_TOOLS` is a real allowlist enforced at the new
  endpoints, not just documentation — passing an unregistered `tool` is a 400,
  so the generic Confirm/Discard surface can't be pointed at an arbitrary MCP
  tool.

## Addendum (2026-07-09): word-level diff highlighting

The initial build rendered each field's From/To as full raw text in a table
cell — functional, but not actually a *diff* (nothing showed what part of the
text changed). Follow-up work in the same PR replaced this with:

- A reusable, presentational `diff_view` partial (`services/web/templates/partials/diff_view.html`)
  — word-level diff highlighting (`<mark class="diff-del">`/`<mark class="diff-add">`, reusing
  the existing `--destructive`/`--pico-color-green-500` tokens), with an **Inline** unified view
  (default) and a **Side by side** toggle (pure-Basecoat Tabs), documented in the `collective-ux`
  skill's new "Diff card" section.
- All diffing/markdown-rendering logic lives in Go (`services/web/diffview.go`), never the
  template. A hand-rolled word-level diff (no new dependency — nothing suitable is vendored in
  the monorepo) feeds two render paths: markdown fields (bio) render through the same safe,
  non-`html.WithUnsafe()` goldmark instance the ordinary reply-bubble `markdown` template func
  uses, via a Unicode-Private-Use-Area sentinel-protect-then-restore technique so the diff's own
  highlight tags survive markdown conversion without loosening goldmark's escaping of any real
  raw HTML in the source; list fields (skills) get item-level plain-escaped diffing.
- Deliberately decoupled from the confirm/discard flow (the partial takes no action buttons) so a
  future feature that just needs to *show* a diff — not run a confirm-gated tool — can reuse it
  directly.

## Alternatives considered

- **Leave `update_my_profile` as model-narrated prose and treat #575 as
  pure polish.** Rejected: it's the same trust gap ADR-0168 already
  identified and fixed once — a "never silently overwrite" precedent
  (ADR-0167/0170) that depends on the model actually surfacing the diff has
  no structural guarantee behind it.
- **A profile-specific diff card, ported to a generic shape only when a
  second tool actually needs it.** Rejected per ADR-0170's own backlog: two
  near-term candidates (notification prefs, workspace defaults) are already
  named, and the generic shape costs little more than the specific one — a
  `tool`/`title` field and a registered-set check, not a redesign.
