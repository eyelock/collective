# ADR-0044: `consultancy` engagement level — proposed terms, accept/decline, multi-turn engagement

**Status:** Accepted
**Implementation:** Implemented
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

`consultancy` is the fourth and heaviest engagement-spectrum level (PRD **FR26**:
"capability probe → assistant → question → consultancy (formal engagement)").
**FR28** sharpens it: *"Partners can propose consultancy engagement terms when a
request requires formal professional involvement."*

What exists today is intent-capture only. ADR-0020 shipped `review` (the
multi-turn, *un*paid, goodwill level) and deliberately left `consultancy` as a
"coming soon" gesture that records demand into `consultancy_intent` — "Phase 3
scope informed by real demand rather than guesses." Concretely, today we have:

- `consultancy_intent` table + `InsertConsultancyIntent` (gateway `review_store.go`);
- CLI `collective consultancy-intent submit`;
- web `handleConsultancyIntent` ("Thanks — Phase 3 will follow up").
- `interactions.engagement_level` CHECK **already** allows `'consultancy'`;
  `validEngagementLevel` **already** accepts it. The `handleInteract` switch
  currently lets `consultancy` fall through its `default` arm and be treated as
  `assistant` (see `services/gateway/main.go` ~line 489).

This ADR turns that gesture into a real engagement level. It is **review-like**
(multi-turn, threaded, notified, metered-per-turn, expiry-aware) **plus** the
three things review explicitly has *not*: **proposed terms**, an
**accept/decline** gate before the conversation starts, and a **compensation**
representation.

**Out of scope:** roles / membership tiers /
RBAC (Associate / Contractor / Partner-progression are a separate capability). Consultancy uses the identities that exist today; it
introduces **no new role, permission slug, or membership tier**. Authority is
expressed through agent **ownership** and engagement **participation**, exactly
as `review` does — not through RBAC.

## Decision

Add a real `consultancy` engagement level with a dedicated lifecycle object,
reusing the `review` machinery's *shapes and integration points* (turn rows,
outbox events, notifier projection, expiry tick, the ADR-0030 store seam) while
keeping a **separate engagement table** for the negotiation + terms that review
does not have.

### 1. Lifecycle & roles

Two parties, named to avoid confusion with review's asker/target:

- **provider** — the Partner offering the consultancy. Owns the agent, **proposes
  the terms** (FR28). (≈ review's `target` / agent owner.)
- **client** — the Partner the proposal is made to. **Accepts or declines**, and
  is the party the advisory compensation figure is "owed by". (≈ review's `asker`.)

```
  consultancy_intent (exists today — demand front door, client-expressed)
            │  (optional link)
            ▼
   propose ─────────▶ ┌──────────┐ accept (client)  ┌──────────┐ resolve ┌──────────┐
  (provider, on       │ proposed │ ───────────────▶ │ accepted │ ──────▶ │ resolved │
   their own agent)   └────┬─────┘                  └────┬─────┘ (either)└──────────┘
                           │ decline (client)            │ turns (either party)
                           ▼                             │
                      ┌──────────┐                       │
                      │ declined │                       │
                      └──────────┘                       │
                           ▲ (no client response within proposal-expiry)
                      ┌──────────┐
                      │ expired  │
                      └──────────┘
```

- **propose** — the provider proposes terms on one of *their own* agents to a named
  client. Creates the engagement in `proposed`. The originating `intent_id` is an
  optional link.
- **accept / decline** — only the client. `proposed → accepted` (active) or
  `proposed → declined` (terminal).
- **turn** — once `accepted`, either party posts turns (the engagement
  conversation). Identical shape to review turns.
- **resolve** — either party, `accepted → resolved` (terminal).
- **expired** — a `proposed` engagement nobody acts on goes `proposed → expired`
  after the proposal-expiry window (silent, via the notifier tick). **`accepted`
  engagements do not auto-expire** — a formal commitment ends by explicit
  `resolve`, not by silence (see §4 and "what's deferred").

Status machine (5 states): `proposed → accepted | declined | expired`;
`accepted → resolved`.

### 2. Data model — a dedicated engagement table, reusing the turn shape

**Decision: a new `consultancy_engagements` table + `consultancy_turns` table.
Do *not* overload `review_threads`.**

Justification (reuse the review-thread machinery where it fits; do not fork a
parallel threading system):

- The **multi-turn conversation** *is* review's turn machinery, structurally. So
  `consultancy_turns` mirrors `review_turns` **exactly** (`engagement_id`,
  `author_partner`, `body`, `outbox_id`, `posted_at`), each turn emits one
  `interaction.executed` event (the meter counts turns for free), and turn-posting
  reuses review's atomic pattern (insert turn + bump `last_activity_at` + emit
  outbox event in one tx).
- The **negotiation + terms**, however, are genuinely different from a review
  thread: a richer 5-state machine, a proposer/recipient asymmetry, and
  ~five terms columns that are meaningless for a review. Overloading
  `review_threads` would mean (a) extending its `status` CHECK from 3 states to a
  conflated 6-state set, (b) adding ~five columns that are NULL for every review
  row, and (c) teaching the review expiry tick and review list/get queries to
  filter out consultancy rows. That is the "pollution" cost; a separate table is
  cleaner and keeps each lifecycle legible. This is **not** a parallel threading
  system — it is the same turn/outbox/notifier substrate with a distinct
  lifecycle header.

```sql
CREATE TABLE consultancy_engagements (
  id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id         UUID NOT NULL REFERENCES collectives(id),
  provider_partner      UUID NOT NULL REFERENCES partners(id),   -- proposer / agent owner
  client_partner        UUID NOT NULL REFERENCES partners(id),   -- accepts / declines
  agent_id              UUID NOT NULL REFERENCES agents(id),
  intent_id             UUID REFERENCES consultancy_intent(id),  -- nullable: originating demand
  topic                 TEXT NOT NULL,                           -- short summary ≤ 200 chars
  scope                 TEXT NOT NULL,                           -- the proposal / terms body
  compensation_amount   NUMERIC(12,2) NOT NULL DEFAULT 0,        -- advisory; see §3
  compensation_currency TEXT NOT NULL DEFAULT 'USD',
  compensation_note     TEXT,                                    -- "per hour" / "fixed" / milestones
  sla_note              TEXT,                                    -- declarative SLA, NOT enforced (§4)
  status                TEXT NOT NULL DEFAULT 'proposed'
                        CHECK (status IN ('proposed','accepted','declined','resolved','expired')),
  outbox_id             UUID NOT NULL,                           -- the propose event
  proposed_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_activity_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  responded_at          TIMESTAMPTZ,                             -- accept/decline time
  resolved_at           TIMESTAMPTZ,
  resolved_by           UUID REFERENCES partners(id)
);
CREATE TABLE consultancy_turns (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID NOT NULL REFERENCES collectives(id),
  engagement_id   UUID NOT NULL REFERENCES consultancy_engagements(id) ON DELETE CASCADE,
  author_partner  UUID NOT NULL REFERENCES partners(id),
  body            TEXT NOT NULL,
  outbox_id       UUID NOT NULL,
  posted_at       TIMESTAMPTZ NOT NULL DEFAULT now()
);
```

Indexes mirror review's (provider/client + `last_activity_at`, partial on open
states; turns by `engagement_id, posted_at`). `interactions.engagement_level`
needs **no** change — `'consultancy'` is already in the CHECK.

### 3. Terms + compensation — advisory, not money (consistent with ADR-0033)

ADR-0033 established that "the platform has no money in it" and cost is an
**advisory interaction-count proxy**, never an authoritative ledger. Consultancy
terms follow the same honesty: the compensation figure is a **recorded, agreed
number for the engagement** — *not* a transaction, invoice, or payment.

- `compensation_amount` / `_currency` / `_note` capture what the two parties
  agreed, for the record and for display. No payment rail, escrow, or invoicing.
- Compensation is **orthogonal to the ADR-0033 cost proxy.** Consultancy turns
  still emit `interaction.executed` and the meter counts them as *volume*, exactly
  like review turns. The negotiated fee is a standalone figure on the engagement
  row; it is **not** derived from interaction counts and does **not** feed
  `cost_distribution_policy`. Reconciling "negotiated professional fees" with the
  "per-interaction proxy" is **deferred** — when real billing arrives it
  supersedes both this ADR and ADR-0033 rather than extending them.

### 4. SLA / expiry semantics

Two distinct timers, only the first auto-enforced in this slice:

1. **Proposal expiry (enforced).** A `proposed` engagement the client neither
   accepts nor declines flips `proposed → expired` after
   `CONSULTANCY_PROPOSAL_EXPIRY` (env, default **14 days**) of inactivity. This
   **reuses the notifier's existing expiry tick** — `expireStaleThreads` gains a
   sibling `expireStaleProposals`, same 60-second tick, same silent semantics
   (review expiry emits no notification; we match it).
2. **Engagement SLA (declarative only).** `sla_note` records the SLA the provider
   committed to ("first response in 2 business days; deliverable in 2 weeks"). It
   is **displayed, not enforced** — `accepted` engagements do **not** auto-expire
   on inactivity (unlike review threads): silently expiring a paid commitment is
   the wrong default. Structured SLA fields + breach detection are deferred.

### 5. Gateway routing, CLI, web (conventions, unchanged from review)

- **Gateway.** `handleInteract`'s switch gains `case "consultancy":
  s.handleConsultancyInteraction(...)`, mirroring the `review` arm. It branches on
  the payload: no `engagement_id` → **propose** (caller must be
  `ar.Agent.OwnerPartner`, i.e. the provider proposing on their own agent);
  `engagement_id` present → **post a turn** (status must be `accepted`; caller
  must be provider or client). Management verbs are dedicated endpoints mirroring
  `/v1/reviews*`: `POST /v1/consultancy/{id}/accept`, `…/decline`, `…/resolve`,
  `GET /v1/consultancy`, `GET /v1/consultancy/{id}`. The store seam follows
  ADR-0030 (interface + `pgx` impl in `consultancy_store.go`; decision logic in
  `consultancy.go` handlers). **Coordinates with the keystone (#69/ADR-0038)
  runtime-dispatch arm**: that lives in the switch `default`; the `consultancy`
  arm is added above it and does not change runtime dispatch.
- **CLI.** A `collective consultancy` verb group: `propose`, `accept`, `decline`,
  `reply`, `show`, `list`, `resolve` — mirroring `clients/cli/reviews.go`. (The
  existing `consultancy-intent submit` verb stays as the demand front door.)
- **Web.** A consultancy surface following the proven convention
  (`handlers_consultancy.go` + `consultancy*.html` + `base.html` nav + routes),
  modelled on `handlers_gaps.go` / the reviews pages.
- **Notifier.** A `case "consultancy":` projection: `proposed → client`,
  `accepted → provider`, `declined → provider`, `turn → other party`,
  `resolved → other party`. Same `subject_id` mechanism (ADR-0022).

## Alternatives considered

- **Overload `review_threads` with terms columns + extra statuses.** Rejected —
  pollutes a clean table with ~5 always-NULL columns and conflates two state
  machines into one CHECK; forces the review expiry/list/get paths to filter by
  level. The shared substrate is the *turn/outbox/notifier* layer, not the
  lifecycle header.
- **Client-initiated request, provider responds with terms (a `requested` state
  before `proposed`).** Rejected for the foundational slice — adds a state for no
  functional gain; the existing `consultancy_intent` already *is* the
  client-expressed demand front door, and FR28 centres the **provider proposing**.
  The provider reads intents and proposes; `intent_id` links the two.
- **Wire compensation into ADR-0033's `cost_distribution_policy`.** Rejected — the
  proxy is per-interaction *volume*; a negotiated professional fee is a different
  quantity. Conflating them now would bake a wrong model in before real money
  exists.
- **Auto-expire `accepted` engagements like review threads.** Rejected — a formal,
  compensated commitment should not silently die; it ends by explicit `resolve`.
  Only the *proposal* stage expires.
- **Counter-proposals / amend-after-propose.** Deferred — `decline` + re-`propose`
  is the path for now; `propose` is one-shot.

## Consequences

**Positive:**
- The engagement spectrum is finally complete end-to-end (probe → assistant →
  question → review → consultancy), each level a metered interaction shape.
- Maximum reuse of proven machinery: turns, outbox events, notifier projection,
  the expiry tick, and the ADR-0030 store seam are all the review patterns.
- No new RBAC — authority is ownership + participation, already enforced for
  review.
- Compensation is captured honestly (advisory) without pretending money exists.

**Negative / costs:**
- A third turn-bearing table (`review_turns`, `questions`, now
  `consultancy_turns`); consumers that want "all threaded activity" must union
  three shapes. Accepted — the alternative (one overloaded table) is worse.
- A second expiry timer in the notifier (`expireStaleProposals`).
- `compensation_amount` is advisory and **must** be surfaced as "agreed terms,
  not an invoice" in the UI, or it will be mistaken for real billing.

## What's deferred

Real money / payment / invoicing / escrow; structured + enforced SLA and breach
detection; auto-expiry of `accepted` engagements; counter-proposals / amending
terms; multi-party engagements (strictly two-party, like review); reconciling
compensation with the ADR-0033 cost proxy; any new role/tier.

## References

- PRD **FR26** (four graduated engagement levels), **FR28** (propose terms)
- **ADR-0020** (`review` engagement level — the closest precedent; turn/outbox/
  notifier/expiry machinery reused here)
- **ADR-0030** (domain logic + repository seam — the store pattern)
- **ADR-0033** (cost as advisory interaction-count proxy — compensation honesty)
- **ADR-0022** (`subject_id` on notifications), **ADR-0036** (diff-coverage gate
  excludes `*_store.go` + `main.go`), **ADR-0038** (runtime-dispatch switch arm to
  coordinate with)
- `services/gateway/reviews.go`, `services/gateway/review_store.go`,
  `services/notifier/main.go`, `clients/cli/reviews.go`, `services/web/handlers_gaps.go`
