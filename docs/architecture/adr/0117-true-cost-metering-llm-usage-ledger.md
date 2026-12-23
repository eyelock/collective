# ADR-0117 — True cost metering: a per-call LLM usage ledger

**Status:** Accepted
**Implementation:** Implemented — the `llm_usage` ledger + effective-dated `llm_price_book` (seed migration); both LLM producers emit `llm.usage` over the outbox (gateway agent-invoke via `emitLLMUsage` + concierge `POST /v1/llm/usage`); the logger projects and prices each row; the meter `GET /v1/usage/cost` read surface + web cost view present true spend (E2E chapter 56). Amended 2026-06-23 — see below.
**Date:** 2026-06-20
**Builds on:** ADR-0012 (Postgres outbox substrate), ADR-0033 (cost as a live interaction-count proxy — this is the "real token accounting" it named), ADR-0040 (usage-aggregate projection + denormalised `owner_partner`), ADR-0061 (concierge orchestration — the second LLM call site), ADR-0030/0036 (repository seam + the E2E-owned diff-cover exclusion)
**Supersedes:** — (deliberately does **not** supersede ADR-0033; see §6)

> **Amended 2026-06-23 — dated model IDs price off the base alias.** §3's price
> match was exact on `(vendor, model)`. But the recorded `model` is what the
> vendor *echoes*, which for Anthropic is a dated snapshot
> (`claude-haiku-4-5-20251001`) while the price book is seeded with the undated
> base (`claude-haiku-4-5`) — so real calls priced at `$0`, flagged unpriced. The
> match is now **exact-OR-base-alias-prefix**: a recorded model matches a
> price-book row when it equals it *or* begins with it followed by `-` (`$model
> LIKE model || '-%'`; the `-` guard blocks `claude-haiku-45` ≠ `claude-haiku-4`),
> with an exact (incl. dated) row preferred, then the longest/most-specific base,
> then the newest effective rate. The recorded model keeps the exact echoed string
> for audit; only the *lookup* tolerates the suffix. Applied to both lookup sites
> (the logger ledger insert and the gateway catalogue rate-card) so a model's
> displayed rate matches what its usage is billed.

---

## Context

The platform has never recorded what an LLM call actually costs. Cost today is a
proxy: ADR-0033 derives it on read as `interaction_count × unit_cost`, an
Admin-set multiplier over `usage_aggregates`. No tokens, no model, and no vendor
are captured anywhere — `interactions` stores neither, and `usage_aggregates`
keys on `(collective_id, caller_partner, agent_id, engagement_level, period_day,
status)` with counts only. ADR-0033 was explicit that this is advisory and that
*"when real token/£ accounting arrives, it supersedes this ADR rather than
extending it."*

Two things make that arrival now load-bearing:

1. **We're building multi-vendor LLM support** (the provider-adapter ADR that
   follows this one). The entire point — knowing per-`(vendor, model)` cost,
   and one day routing on it — is impossible without per-call token + price
   capture. Metering is the foundation that work stacks on, and it is valuable
   on its own *before* any second vendor exists.
2. **There are two LLM call sites, and one is invisible.** The gateway's
   agent-invoke (`services/gateway/llm.go`, raw Anthropic Messages API) produces
   an `interactions` row. The **concierge** orchestration loop
   (`services/concierge/src/chat.ts`, `@anthropic-ai/sdk`, up to 10 tool
   iterations) produces **nothing** — its spend, potentially the heaviest on the
   platform, is wholly unaccounted.

This ADR captures true cost for visibility. It deliberately does **not** change
how cost is *distributed* — that flip is a separate, later decision (§6).

## Decision

### 1. A dedicated `llm_usage` ledger — not columns on `interactions`

Every LLM call appends one immutable row to a new `llm_usage` table. Spend is a
technical/cost fact; an interaction is a business/engagement record. Conflating
them has no home for concierge spend (no interaction exists) and can't represent
two LLM calls inside one engagement turn. The ledger is the single source of
truth for spend; the meter reads from it.

| Column | Meaning |
|---|---|
| `id` | PK |
| `collective_id` | tenant scope, `NOT NULL` (ADR-0014) |
| `source` | `gateway` \| `concierge` — which call site spent |
| `vendor`, `model` | what produced the tokens (e.g. `anthropic`, `claude-haiku-4-5`) |
| `input_tokens`, `cache_write_tokens`, `cache_read_tokens`, `output_tokens` | the four billed buckets, `NOT NULL DEFAULT 0` — the immutable truth |
| `computed_cost`, `currency`, `priced_at` | cost snapshot + the price-book instant used (§3) |
| `interaction_id` | nullable — gateway calls link to their engagement; concierge calls are `NULL` |
| `caller_partner` | nullable — the partner who triggered the call (recorded even for concierge, for traceability) |
| `agent_id`, `owner_partner` | nullable — denormalised like ADR-0040; `NULL` for concierge discovery |
| `occurred_at`, `recorded_at` | event time / projection time |

### 2. Full four-bucket token fidelity

We capture **regular input, cache-write, cache-read, and output** separately, not
a collapsed input/output pair. Every major vendor prices these four differently
(cache-read ≈10% of input, cache-write ≈125%), and our heaviest spender — the
concierge tool-loop with a long cached system prompt — is exactly the
cached-workload case. Two-bucket capture would be most wrong precisely where the
spend concentrates. The Anthropic response already returns all four
(`usage.{input_tokens, output_tokens, cache_creation_input_tokens,
cache_read_input_tokens}`); both call sites have access.

### 3. An effective-dated price book; snapshot at write, recompute-capable

A new `llm_price_book` table keyed `(vendor, model, effective_from)` carries a
per-million-token rate for each of the four buckets, plus `currency`
(`NUMERIC`, never float). Cost = `Σ (bucket_tokens / 1e6 × bucket_rate)`.

At insert we compute and **store** `computed_cost` against the price-book row in
effect at `occurred_at`, recording `priced_at`. Token counts are immutable facts;
prices drift — so storing the snapshot gives an auditable figure, while the
effective-dating preserves ADR-0033's recompute value: a mispriced row can be
re-priced by an explicit tool, never silently. Initial Anthropic rates for the
models in use ship as a seed migration; an admin price-book editor is deferred.

### 4. Two producers, one writer — over the outbox

Spend is recorded as an `llm.usage` event on the existing Postgres outbox
(ADR-0012); a single consumer projects it into the ledger, so there is exactly
one insert path. The **gateway** emits the event in-process (it already owns
outbox writes). The **concierge** (TypeScript, no outbox writer) records via a
new call-token-authenticated internal endpoint (the ADR-0084 internal-read
pattern, now a write) that emits the same event. Two producers, one ledger
writer.

### 5. Concierge discovery is a collective-borne cost — by construction

Concierge orchestration spend attributes to the **collective**, not to the
partner who happened to be browsing: we don't bill someone for *looking*. Its
ledger rows carry `caller_partner` for traceability but `NULL` `agent_id` /
`owner_partner` and `source='concierge'`. This isn't only a label — it means any
future distribution method (including ADR-0033's `agent_owner`) finds no partner
to attribute these rows to, so they fall to the collective automatically rather
than needing a special case.

### 6. Visibility-only — distribution is untouched here

This ADR **records and surfaces** true cost — per `(vendor, model)`, per agent,
per collective — via new meter read endpoint(s) and a web view, joining the
ADR-0040 analytics surfaces. It changes **nothing** about how cost is split:
ADR-0033's `interaction_count × unit_cost` distribution and its
`even`/`usage_proportional`/`agent_owner` methods stand exactly as-is. Flipping
distribution onto true cost — which forces the markup/margin question and its
interaction with bring-your-own-key economics — is **ADR-0118**, which
**supersedes ADR-0033 §1**. Until then both coexist: counts drive billing, the
ledger drives truth.

## Alternatives considered

- **Token columns on `interactions`.** Smaller diff, reuses the logger pipeline —
  but forces synthetic non-engagement rows for concierge, conflates engagement
  with cost, and can't represent two LLM calls in one turn. Rejected for a
  foundation that must capture *all* spend uniformly.
- **Store only token counts, always recompute cost live.** Truer to ADR-0033's
  "no stored ledger" stance, but leaves no auditable cost-at-the-time figure and
  re-derives every read. Rejected in favour of snapshot-plus-effective-dating,
  which keeps recompute *possible* without making it *mandatory*.
- **Two-bucket (input/output) capture for v1.** Rejected — the cache buckets are
  exactly where the concierge's spend lives; "true" cost without them is
  systematically wrong where it matters most.
- **Bill the browsing partner for concierge discovery.** Rejected — discovery is
  a shared platform good; charging per look is hostile and muddies attribution.

## Consequences

- **The multi-vendor work has its cost foundation.** The provider-adapter ADR
  only has to *add price-book rows and set `vendor`/`model`* — the ledger,
  pricing, and reporting already exist. The same data is exactly what any future
  cost-based routing would read, so deferring routing throws nothing away.
- **No billing behaviour change.** Distribution is untouched (§6); reports gain a
  true-cost view alongside the existing advisory proxy. NFR32's 24h freshness is
  unaffected — the ledger is appended at call time.
- **The ledger store is pure pgx and joins the E2E-owned diff-cover exclude
  lists** (ADR-0030/0036); the pricing math and the `llm.usage` projection are
  unit-tested at the seam with fakes.
- **The price book needs maintenance.** Seeded by migration now; rates change, so
  an admin editor is a named follow-up. A model with no price-book row records
  tokens with `computed_cost = 0` and is flagged in reporting (don't fabricate a
  cost) rather than erroring.
- **`duration_ms` can ride this path later.** ADR-0040 deferred latency for want
  of exactly this gateway→outbox→projection write path; capturing it on the
  `llm.usage` event is an obvious co-traveller, but out of scope here.

## References

- PRD **FR47** (roll-ups per Partner/Agent/Skill/Collective/time — true cost makes these real), **NFR32** (freshness)
- [ADR-0012 — Postgres outbox event substrate](./0012-postgres-outbox-event-substrate.md)
- [ADR-0033 — cost as a live interaction-count proxy + billing RBAC](./0033-cost-distribution-model-and-billing-rbac.md) — the proxy this is the "real accounting" successor to (superseded only when distribution flips, §6)
- [ADR-0040 — usage-aggregate engagement-level + per-agent analytics](./0040-usage-aggregate-engagement-level-and-per-agent-analytics.md) — the reporting surfaces this extends; `owner_partner` denormalisation precedent
- [ADR-0061 — concierge orchestration layer](./0061-concierge-orchestration-layer.md) — the second, currently-unmetered call site
- [ADR-0084 — central party resolver + internal call-token reads](./0084-party-resolver-bindable-review-consultancy-contexts.md) — the internal-endpoint auth pattern the concierge producer reuses
- [ADR-0118 — true-cost distribution](./0118-true-cost-distribution-supersedes-interaction-proxy.md) — supersedes ADR-0033 §1, consumes this ledger
- Forthcoming **ADR-0119** (provider-adapter / multi-vendor + BYOK) — also consumes this ledger
