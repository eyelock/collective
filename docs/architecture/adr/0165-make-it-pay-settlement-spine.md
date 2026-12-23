# ADR-0165 — Make it pay: the settlement spine (invoices, rate cards, BYO-processor collection)

**Status:** Proposed
**Implementation:** Design-only — captured on `investigate/make-it-pay`; scope is the domain model and v1 shape, no build is agreed. Issue [#314](https://github.com/eyelock/collective/issues/314), milestone v0.11.
**Date:** 2026-07-05
**Builds on:** ADR-0117/0118 (true-cost ledger + distribution — the figures this spine collects), ADR-0119 (BYOK caller-pays — the credential philosophy this ADR extends from keys to processor accounts), ADR-0033/0153 (billing RBAC), ADR-0049 + ADR-0094 §6 (attribution law: who the billing principal *is*), ADR-0162 (schedule spine — the booked session this ADR prices), ADR-0097 (unified integrations — where processor credentials live), ADR-0073 (polymorphic `source_kind`/`source_id` — how line items point at their origin), ADR-0160 (graduated-autonomy dial — the issuance dial reuses its shape), ADR-0066 (spine-and-adapter — the `PaymentRail` contract follows the template)
**Relates:** the deferred Costs-tab overhaul (parked at ADR-0158 time "for later-beta real-billing") lands here as §7.

---

## Context

Every billing ADR to date draws the same line and stops at it. ADR-0033: *"cost figures are advisory, not authoritative."* ADR-0117: *"this ADR records and surfaces true cost… it changes nothing about how cost is split."* ADR-0118: *"this makes the numbers real, not the collection… if the product ever needs invoicing, that's its own ADR."*

This is that ADR.

What already exists is a complete cost-*accounting* spine:

- **The `llm_usage` ledger** — immutable per-call vendor spend with full attribution (`caller_partner`, `agent_id`, `owner_partner`, `key_source`, currency) priced against the effective-dated `llm_price_book`.
- **The distribution engine** (`services/meter/distribution.go`) — computes a per-Partner "billed" figure from real spend via the policy dials (`markup_multiplier`, `collective_key_markup`, `partner_key_markup`, `concierge_cost_allocation`) and the split methods. Today its output is a report.
- **Attribution law** — caller-pays (ADR-0094 §6), Associates fold to their introducing Partner (ADR-0049), concierge/discovery spend falls to the collective (ADR-0117). The *billing principal* is already a first-class concept distinct from the actual caller.
- **One advisory money hook** — `consultancy_engagements.compensation_amount/currency/note`, explicitly "a recorded agreed figure, not money."
- **A booking on the way** — ADR-0162's confirmed booking, "a discrete, consented, timestamped thing to charge against. Billing design is explicitly not here."

What does not exist, anywhere: money movement. No processor, no invoice entity, no receivables ledger, no payment-method storage, no rate for a person's time. Turning any computed figure into an actual charge is greenfield — but it is greenfield *on top of* settled attribution and real figures, which is exactly the position the earlier ADRs were building toward.

## Decision (proposed shape)

### 1. One settlement spine, two flow families

There is **one** invoice/settlement domain, not a cost-recovery feature and a separate payments feature. Both money flows the platform has been growing toward are line-item kinds on the same spine:

- **Cost recovery** — a collective collecting the distribution engine's computed "billed" figure from its own Partners (who-pays-whom for LLM spend, finally settled *inside* the system).
- **Partner↔Partner revenue** — a Partner charging another Partner for expertise: a resolved consultancy engagement, a completed booked session.

The unifying abstraction is the **billing relationship**: an ordered (payer party → payee party) pair within a collective, carrying the currency, the issuance dial (§5), and the payee's processor binding (§4). Cost recovery is the relationship (Partner → collective); consultancy revenue is (Partner → Partner). One spine, presets as lenses — the ADR-0073 move applied to money.

### 2. Entities

Gateway-owned tables, standard spine anatomy (tenant-composite FKs, `outbox_id` events):

- **`billing_relationships`** — payer party, payee party (party = partner or the collective, mirroring how ADR-0094 refused a collective-self billing entity for *costs* but settlement genuinely has the collective as a payee), currency, issuance-dial notch, processor binding ref (nullable).
- **`invoice_line_items`** — `kind` CHECK `IN ('metered_usage','engagement_compensation','booked_session')`, polymorphic `source_kind`/`source_id` (paired-null CHECK, the ADR-0073 shape) pointing at the originating record, amount/currency, `accrued_at`, and the invoice ref (NULL while accruing). Immutable once attached to an issued invoice.
- **`invoices`** — lifecycle `draft → issued → settled | voided` (dispute/refund handling is an open question, §OQ), period bounds, totals as a **snapshot** at issue time (an issued invoice never recomputes; the same discipline as `computed_cost` snapshotting in ADR-0117).
- **`payments`** — collection attempts and settlements: rail used, processor ref, status, or an explicit `out_of_band` mark-paid record (who marked it, when). An invoice can settle across multiple payments (partials — open question).
- **`rate_cards`** — new, and the only genuinely new *pricing* concept in v1: what a booked session costs. Per-Partner (optionally per-agent) session rates, effective-dated like the price book. Nothing in the system today prices a person's time; everything else on an invoice derives from figures that already exist.

### 3. Accrual derives; it never invents

Line items are **derived from existing truth**, never computed inside the settlement domain:

- `metered_usage` — a closed distribution period. The line item snapshots the meter's per-Partner billed figure and points at the snapshot. The meter stays a pure reporting engine; settlement is a downstream consumer. One-way dependency, no circularity.
- `engagement_compensation` — engagement **resolve** promotes the advisory `compensation_amount` to an accrued line item. The advisory fields stop being a dead end; they become the agreement the invoice cites.
- `booked_session` — booking **completed** (ADR-0162 lifecycle) × the rate card in effect at booking-confirm time.

This is the load-bearing consequence of the existing architecture: because 0117/0118 made the figures real and attribution is settled law, the settlement spine contains **no pricing logic** except rate cards. If a figure is disputed, the dispute is about the ledger or the policy — both already inspectable — not about opaque invoice math.

### 4. BYO-processor: the payee collects on their own account

The platform **never holds funds and is never merchant of record.** The ADR-0119 BYOK philosophy, extended from vendor keys to processor accounts:

- The **payee** of a billing relationship binds their own processor account (Stripe first) via the unified integrations table (ADR-0097) — the collective binds one for cost-recovery; a Partner binds their own for consultancy/session revenue. "Caller-pays lineage" for keys becomes **"payee-collects lineage"** for money.
- A **`PaymentRail` adapter contract** (spine-and-adapter, ADR-0066): `CreateCharge`/`GetStatus`/webhook ingress, with `ErrUnsupported` honesty. v1 ships two rails: **Stripe-on-payee-account** and **out-of-band** (invoice issued, collection happens outside, payee marks paid — always available, and the v1 floor).
- **Fail-honest** (the 0119 rule verbatim): no processor bound → the invoice still issues and collects out-of-band; a broken binding fails the charge visibly. Never silently charge a different account; never silently not-charge.
- Compliance consequence: since charges run on the payee's own processor account, the payee is the merchant; the platform orchestrates. This largely keeps the platform out of money-transmitter/KYC territory.

### 5. The issuance dial, per relationship

Whether money moves without a human is a **graduated-autonomy dial on the billing relationship**, defaulting to fully gated — the same shape as ADR-0160's notice→…→release dial and 0162's hold→confirm:

1. **draft-only** — line items accrue into a draft statement; a human (the payee side) reviews and issues, then triggers/records collection manually.
2. **auto-issue, gated collect** — periods close and issue automatically; the charge itself waits for human release.
3. **auto-collect** — issued invoices charge automatically on the bound rail; humans handle exceptions.

Default is notch 1. Per-relationship (not per-collective) because trust is a property of the relationship — a collective may auto-collect internal cost-recovery while every Partner↔Partner relationship stays manual. The **payer** always gets notified at issue (ADR-0122 one-model) regardless of notch; the dial governs the payee's automation, never the payer's visibility.

### 6. RBAC

`billing:read` / `billing:configure` (ADR-0033/0153) stay as-is for figures and policy. Settlement adds:

- **`billing:settle`** — issue invoices, trigger/record collection, manage rate cards and relationship dials. Granted to `collective.admin` initially; a Partner is always implicitly able to settle relationships **where they are the payee** (anchor-decides, the ADR-0099 move — your revenue doesn't need an admin grant).
- Parties to an invoice (payer or payee) can always read it, independent of `billing:read`.

### 7. The Costs UX overhaul

`/costs` graduates from a read-only report to the **billing surface** — the overhaul explicitly deferred "to later-beta real-billing" lands here:

- **Statements & invoices** — per-relationship statement view (accruing line items now), invoice list with lifecycle status, invoice detail drilling down to line items → source records (the engagement, the booking, the distribution snapshot) → ultimately the ledger rows. The whole chain inspectable, because §3 made it derivable.
- **Rate cards** — a Partner manages their own session rates; the contractor-card surface (ADR-0077/0162 seam) renders them.
- **Relationship & dial management** — admin configures cost-recovery relationships and dials; Partners see and configure relationships where they're a party.
- **Payment status** — settled/outstanding at a glance, mark-paid for the out-of-band rail.
- Role-aware as today: members see their own payer/payee world; admins see the collective's.

Existing panels (distribution, true-cost by vendor/model, usage explorer) remain — they become the *evidence* layer under the invoices.

### 8. Build shape (indicative slices, ordered)

1. **Spine + metered usage + out-of-band rail** — tables, accrual from distribution period-close, draft→issue→mark-paid, minimal `/costs` statements UI. Proves the whole lifecycle with zero processor risk.
2. **Engagement compensation** — resolve-time accrual; first Partner↔Partner invoices (still out-of-band collection).
3. **Stripe rail** — `PaymentRail` adapter, payee processor binding via integrations, webhook ingress, auto-collect notch unlocked.
4. **Rate cards + booked sessions** — depends on the schedule spine build (#313); completes the #314 pairing.
5. **Costs UX overhaul completion** — the full §7 surface.

Each slice ships its tutorial + e2e chapter (house rule). Sequencing note: slice 4 is gated on ADR-0162's build landing; slices 1–3 are not.

## Consequences

- Who-pays-whom finally settles **inside** the system; every prior billing ADR's "out of band" escape hatch becomes one rail among others rather than the only option.
- The advisory compensation fields and the (future) booking record acquire the meaning they were shaped for; no schema unwinding.
- The platform takes on invoice-of-record responsibility (snapshot discipline, immutability, audit) but **not** funds custody or merchant-of-record status.
- New secret material: processor credentials (API keys, webhook signing secrets) in the integrations table; webhook ingress is a new attack surface and must verify signatures fail-closed.
- The meter/logger pipeline is untouched; settlement is purely downstream.

## Open questions

1. **Disputes, refunds, credit notes** — is `voided` enough for v1, or does an issued-invoice correction flow (credit note) need to exist from day one? Refunds interact with the rail adapter contract.
2. **Partial payments** — does v1 allow an invoice to settle across multiple payments, or is it pay-in-full?
3. **Currency** — single-currency-per-relationship with USD default seems right (all money columns already default USD); is multi-currency per collective a real near-term need?
4. **Cancellation ↔ billing** (ADR-0162 OQ3) — a cancelled confirmed booking: fee, partial fee, or nothing, and with what notice? The two ADRs deliberately left this to whichever built second; it lands here or in the schedule build.
5. **Metered-usage payer identity for Associates** — attribution folds Associates into the introducing Partner (0049); confirm the invoice payer is therefore always the introducer, never the Associate, and that the invoice line shows the fold.
