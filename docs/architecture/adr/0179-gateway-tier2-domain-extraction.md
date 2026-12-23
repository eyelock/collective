# ADR-0179 — Gateway Tier 2 domain extraction: breaking the 9-cycle tangle

**Status:** Proposed
**Implementation:** Not started.
**Date:** 2026-07-20
**Builds on:** ADR-0178 (gateway domain moratorium + Tier 0/1/2 migration order), ADR-0176 (two-tier CI / stacked-PR cost model — this ADR's stack follows the same shape)
**Relates:** #428 (parent tracking issue), #794 (Tier 1 stack tracker, closed)

---

## Context

ADR-0178 named nine confirmed bidirectional production dependencies inside
`services/gateway` that block a clean `internal/<domain>` extraction, and
deliberately left resolving them as follow-on work:

> Nine confirmed bidirectional production dependencies exist today:
> `tickets`↔`bindings`, `tickets`↔`review`, `integrations`↔`bindings`,
> `forums`↔`evals`, `forums`↔`bindings`, `forums`↔`notifications`,
> `external_authors`↔`forums`, `integrations`↔`containers`,
> `bindings`↔`spine_writers`. Each is a real Go import cycle the moment
> either side becomes its own package.

Tier 1 has since landed in full (#794, seven domains moved: `schedule`,
`recognition`, `safeguards`, `platform_model_admin`, `transitions`,
`consultancy`, plus the `questions`/`echo`/`visibility` cleanup — consolidated
in PR #797). That work proved the extraction pattern this ADR reuses: a
`Deps` struct replacing `*server` for the moving domain's handlers, a narrow
locally-defined interface for anything it still needs from a domain that
hasn't moved yet, a small `package main` adapter implementing that interface
against the real (still-flat) store/type, and — when the moving domain's
*own* functions are called directly by other still-flat domains — a thin
forwarding wrapper left behind in `package main` so those call sites need no
changes. `internal/transitions`/`transitions_wrapper.go` and
`internal/safeguards`/`safeguards_wrapper.go` are the cleanest worked
examples.

**The coupling data behind the 9-pair list is a snapshot dated 2026-07-12** —
before any Tier 1 work landed. Two of the nine pairs turn out to be
substantially dissolved by the `transitions` move alone, discovered by
re-checking the *current* code rather than trusting the snapshot (§Decision,
Stage 0). The remaining seven are still real and are what this ADR designs a
resolution and an order for.

## Decision

### The pattern doesn't change — only the sequencing question does

A "bidirectional dependency" only blocks extraction if you try to move one
side while pretending the other side doesn't exist. The Tier 1 pattern
already handles one-directional cross-domain calls (a thin wrapper covers the
"other domains call my moved function directly" case; a narrow interface
covers the "I still need something from an unmoved domain" case). A genuine
cycle is just **both of those, one per side, applied in sequence**: move the
side with the lighter outbound dependency first (giving the heavier side a
thin wrapper to call through, same as any Tier 1 slice), then move the second
side once the first side already has a clean exported interface to adopt
instead of an unexported `package main` type. No new mechanism is needed —
Tier 2 is Tier 1's pattern applied twice per pair, in the right order.

That reframes this ADR's actual job: not "invent a resolution per pair" but
**pick the order**, because `bindings` and `forums` are each present in four
of the nine pairs — moving either one first, before its partners have clean
interfaces to offer, would force real interface design under time pressure.
Moving them last, once every partner domain already exports what they need,
turns their extractions into something much closer to mechanical too.

### Stage 0 — two pairs are already mostly resolved (verify, don't re-derive)

Checked against current `develop` (not the 2026-07-12 snapshot):

- **`bindings`↔`spine_writers`.** The only edge from `bindings` into
  `spine_writers` is `binding_fanout.go:455: outboxID := newUUID()`, and
  `newUUID()` (`spine_writers.go:403`) is `return uuid.New().String()` — a
  one-line wrapper around `github.com/google/uuid`, not domain logic. Fix:
  call `uuid.New().String()` directly in `binding_fanout.go` (already an
  indirect import via `google/uuid` elsewhere in the binary). This deletes
  the edge outright — no interface, no wrapper, no design decision. Do this
  as a 5-minute pre-slice, not a "cycle resolution."
- **`tickets`↔`review`.** `review.go`/`review_store.go`'s entire dependency
  on "tickets" (10 refs in the snapshot: `nullIfEmpty`, `nullUUIDIfEmpty`,
  `transitionInsert`, `rungSupersededError`) is verified to be **entirely
  `internal/transitions` symbols**, reached through
  `transitions_wrapper.go`'s type aliases (`transitionInsert =
  transitions.Insert`) and forwarding method
  (`(s *server) rungSupersededError`) — none of it touches `tickets` at all
  today. This pair was already resolved as an unplanned side effect of the
  Tier 1 `transitions` move; the snapshot just hadn't caught up. The one
  remaining edge, `tickets`→`review` (`ticket_store.go:262`'s
  `scanTicketSummary(sc rowScanner)`, using `rowScanner` defined in
  `review_store.go:93` — `interface { Scan(dest ...any) error }`, the
  standard shape satisfied by both `pgx.Row` and `pgx.Rows`), is a generic
  helper type with zero domain content. Fix: `tickets` defines its own
  one-line copy of `rowScanner` instead of importing `review`'s. Also a
  pre-slice, not a design decision.

After Stage 0, the real remaining count is **seven** pairs, not nine.

### Extraction order and per-pair resolution

Numbered in landing order. Each row names which side moves in that slice,
what narrow interface it exports or consumes, and what (if anything) stays a
`package main` thin wrapper for callers that haven't moved yet.

1. **`spine_writers`** (unblocked by Stage 0). Moves with a narrow
   `BindingsWriter` interface (`CreateDiscussionBinding`) consumed from
   `bindings` (still flat — package-main adapter), plus whatever narrow
   interfaces it already needs onto `forums`/`tickets`/`inbound` (these are
   one-directional today, so ordinary Tier 1-shaped adapters, not new
   cycles).
2. **`webhooks`** (the domain ADR-0178/#428 already flagged as blocked on
   this exact tangle). Once `spine_writers` is `internal/spine_writers` with
   clean exports, `webhooks`→`spine_writers` (currently `*server`-holding
   `discussionSpineWriter`/`taskSpineWriter`) becomes an ordinary Tier
   1-shaped move: import the package directly, no adapter needed.
3. **`containers`**. Narrow `IntegrationCredsResolver` interface
   (`IntegrationHead`, `GetPartnerIntegrationCreds`) onto `integrations`
   (still flat — adapter). `integrations`→`containers`
   (`listContainersForAdapter`, 1 ref) stays a thin wrapper.
4. **`integrations`**. First, promote `listTruncationLimit`
   (`integrations`→`bindings`, 4 refs, a pagination constant/helper with no
   domain logic — same shape as Stage 0's fixes) to a shared leaf or
   duplicate it, same as `rowScanner`. Then `integrations` moves with a
   narrow `BindingsCredsReader`-shaped interface onto `bindings` (still flat
   — adapter) for `GetPartnerIntegrationCreds`/`validAdapters`/
   `requireIntegrationManage`, and adopts `internal/containers`'s already-
   exported interface directly (no adapter needed, `containers` moved in
   slice 3).
5. **`external_authors`**. Narrow interface onto `forums` (still flat —
   adapter) for `resolveExternalStarters`/`scopeAdapters`/
   `resolveScopeAuthors`/`humanizeAdapter`. `forums`→`external_authors`
   (`DiscussionSummary`, 2 refs) stays a thin wrapper.
6. **`tickets`**. Narrow `BindingsMirror`-shaped interface onto `bindings`
   (still flat — adapter) for `ListTaskBindings`/
   `mirrorTaskStatusViaBindings`/`mirrorTaskCommentViaBindings`/
   `mirrorTaskCloseViaBindings`. `bindings`→`tickets`
   (`newTicketAuthz`/`AddComment`/`requireTicketWrite`/`GetTicketLifecycle`,
   12 refs — the heavier direction) stays a thin wrapper for now; `bindings`
   adopts `internal/tickets`'s clean exports directly when it moves last
   (slice 9).
7. **`review`**. After Stage 0, no design work remains — apply the standard
   Tier 1 move (`Deps` struct, own `Store` interface). Verify the
   `rowScanner` fix from Stage 0 landed; nothing else blocks this slice.
8. **`forums`** (deliberately second-to-last, per ADR-0178's own framing —
   this is where three of the four remaining light-direction edges resolve
   at once). Adopts `internal/evals`'s already-exported interface directly
   for the `preview` calls (`evals`→`forums`, 8 refs — this is `evals`
   calling `forums`, so once `forums` exports its own `Preview`-shaped
   function, `evals`'s existing `Dispatcher` call site swaps to it with no
   `evals`-side redesign); same for `internal/notifications` (partial
   already) and the now-moved `internal/external_authors`. `forums`'s own
   light-direction needs — `evals`→`forums`'s reverse, `composeSkillsContext`
   (1 ref) and `notifications`→`forums`'s reverse, `parseLimitOffset`
   (1 ref) — are both generic-shaped helpers, likely Stage-0-style
   promotions once inspected at slice time, not new design. `forums`↔
   `bindings` (7/6, the most evenly-matched pair in the whole tangle) is the
   one real two-way interface `forums` must design here: it exports a narrow
   `BindingMirror`-shaped interface for `bindings`'s
   `mirrorDiscussionViaBindings`/`ListBindingsForDiscussion`/
   `forumBindingAuthz` calls (bindings still flat — adapter), and consumes a
   thin wrapper for its own `GetDiscussion`/`PostMessage`/
   `memberSlackHandle` calls into `bindings` (still flat — wrapper), same
   shape as every other pair, just genuinely present on both sides instead
   of one dominating.
9. **`bindings`** (last, deliberately). By this point every domain it
   touches — `tickets`, `integrations`, `forums`, `spine_writers` — already
   exports a clean `internal/<domain>` interface. `bindings`'s own move
   becomes close to Tier 1-mechanical: import each already-moved package's
   exported type instead of reaching into unexported `package main`
   functions. This is the payoff of the ordering, not a separate design
   decision.

### Stack shape

One `git-spice` stack per the `collective-stacking` skill and ADR-0176's
cost model, same shape as the Tier 1 stack (#794): integration branch
`feat/gateway-tier2-domain-moves` off `develop`, nine (or eleven, counting
the two Stage 0 pre-slices) slices stacked on it in the order above, one
consolidation PR paying the full E2E + diff-coverage bill once. A tracking
issue gets filed alongside the first slice with the same ASCII-diagram +
checkbox-list shape #794 used, linked from #428.

Each slice's `Deps`/interface/wrapper choice above is a starting design, not
a contract frozen in stone — if a slice's actual code turns up a wrinkle this
ADR's desk analysis didn't anticipate (matching what happened repeatedly in
Tier 1: `consultancy` needing a `Visibility` seam and a wider
`SupersessionChecker` than scoped, `platform_model_admin`'s store-file
diff-coverage-exclude gap), the slice documents the deviation in its PR body,
same discipline Tier 1 already established. What this ADR fixes is the
*order* and the *shape of each pair's resolution* — not a guarantee that
zero surprises remain.

## Consequences

**Positive**
- Reduces "nine hard design problems" to "seven, two of which needed
  verification not invention" — a real simplification the stale snapshot
  was hiding, caught by checking current code before drafting this ADR
  rather than trusting the 2026-07-12 numbers.
- No new extraction mechanism — Tier 2 reuses exactly the `Deps`/narrow-
  interface/thin-wrapper pattern proven eleven times across Tier 0/1, just
  sequenced so both sides of each cycle get resolved instead of one.
- The ordering turns `bindings`'s extraction — named in ADR-0178 as one of
  "the two hardest-won extractions" — into a close-to-mechanical move by
  construction: every partner domain already has a clean interface to adopt
  by the time `bindings` itself moves.
- `webhooks`, already blocked and flagged in #428, gets an explicit unblock
  point (slice 2, immediately after `spine_writers`) instead of staying an
  open-ended "Tier 2, someday."

**Costs / deferred**
- This is still a nine-to-eleven-slice stack — the largest single workstream
  this migration has produced, larger than Tier 1's seven. Sequencing risk is
  real: a slice landing out of order (e.g. `bindings` before its partners)
  reintroduces exactly the cycle this ADR sequences around.
- The per-pair resolutions above are informed by reading the actual call
  sites (function names, ref counts) but not by reading every line of every
  function's body — a slice may discover its named interface needs to be
  wider (as `consultancy`'s did) or that a "trivial" edge (§Stage 0's
  `rowScanner`/`newUUID`) has a less-trivial caller elsewhere not caught by
  the coupling scan. Named as informed-but-not-final by design, per this
  ADR's own "starting design, not a contract" note above.
- `forums`↔`bindings` (slice 8/9's boundary) remains the one pair where both
  directions are genuinely substantial (7 vs 6 refs) — the interface design
  there is real work, not a formality, even with every other pair already
  resolved by the time it's reached.
- The coupling snapshot itself is not re-run as part of this ADR — Stage 0's
  fixes were verified by hand against the two smallest pairs. If any of
  slices 3–9 turn up a similarly stale count, that's a live-code check at
  slice time, not a reason to distrust the ordering here.
