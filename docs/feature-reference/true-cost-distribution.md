<!-- audience: contributor -->
# Tutorial 58: True-Cost Distribution (ADR-0118)

Cost distribution no longer counts interactions — it sums **real money**. The
per-Partner split is `Σ computed_cost` over the ADR-0117 `llm_usage` ledger, and
every `key_source` (ADR-0119) is a billable bucket with its own markup. This
supersedes ADR-0033 §1 (the `interaction_count × unit_cost` proxy); ADR-0033 §2
(billing RBAC) stands unchanged.

The automated twin is [`tests/e2e/58-true-cost-distribution.sh`](https://github.com/eyelock/collective/blob/main/tests/e2e/58-true-cost-distribution.sh).

## Why

[ADR-0117](../architecture/adr/0117-true-cost-metering-llm-usage-ledger.md) made
real per-call cost visible but left distribution on the advisory proxy. Leaving
the bill on an interaction count once true cost is known is dishonest, so
[ADR-0118](../architecture/adr/0118-true-cost-distribution-supersedes-interaction-proxy.md)
flips the basis. The flip forces two questions the proxy never had to answer —
**margin** (raw cost or cost-plus?) and **BYOK** (who bore the cost when a call
ran on someone's own key?). Both are answered by modelling each `key_source` as a
*billable bucket with a rate*:

- `markup_multiplier` (platform key, default **1.0**) — the recoverable bucket; `>1.0` recovers ops overhead.
- `collective_key_markup` (default **0.0**) — the collective's own shared key paid out of band; not re-billed by default.
- `partner_key_markup` (default **0.0**) — a Partner's own (BYOK) key paid out of band; not re-billed by default (no double-charge).

A row's bill is `computed_cost ×` its bucket's markup. The raw `computed_cost`
always surfaces as **true cost** beside the billed figure, so BYOK/collective
usage is visible even when it bills 0. Recovering or taxing those buckets later is
a configuration value change, not a model change.

## How it works

Costs page, Distribution tab with the per-partner breakdown.

![Costs page, Distribution tab with the per-partner breakdown](images/true-cost-distribution-costs-distribution.png)

`GET /v1/usage/distribution` (meter, `billing:read`) reads the policy, sums
`computed_cost` from `llm_usage` per Partner (`services/meter/distribution.go`,
`partnerCostSQL`), merges the per-Partner interaction counts from
`usage_aggregates` (the side-by-side volume signal), and applies the policy in the
pure `computeDistribution`:

- **`method`** splits the *agent-attributable* cost (rows with an `owner_partner`):
  `usage_proportional` / `agent_owner` give each Partner their own rows; `even`
  spreads the pool across participants. The record of a skill eval run a member
  starts, and of an agent eval run's grading calls, names that member as
  `owner_partner` (ADR-0156 §4), so under the first two methods it is theirs.
  The record of a scheduled Gold run names the member who enrolled the skill
  ([ADR-0146](../architecture/adr/0146-gold-continuous-regression-drift-alerting.md) §6).
  Scheduled Gold records written by earlier releases name no owner and are not
  corrected.
- **A call that helps write a skill or grade an answer** names the member who
  asks as `owner_partner`, so under the first two methods it is theirs. This
  covers suggested eval cases, an improved description, a draft from a
  transcript and `POST /v1/evals/judge`. The
  [eval payer setting](./bronze-smoke-run.md#who-pays) does not cover these
  calls. Records written by earlier releases name no owner and are not
  corrected. Earlier releases also wrote two records for each improved
  description, and both stay in the ledger.
- **A record the collective pays for** (`payer = 'collective'`, a skill eval run
  under the [eval payer setting](./bronze-smoke-run.md#who-pays)) is shared
  evenly across participants under every `method` and every
  `concierge_cost_allocation`.
- **`concierge_cost_allocation`** is a separate dial for the collective-borne
  *concierge-discovery* cost (NULL `owner_partner`, ADR-0117 §5): `even` (default)
  spreads the pool; `per_caller` attributes each row to the recorded caller.
  Every other record with no owner is split the same way, including routing
  sweeps.
- An Associate's caller-attributed cost folds into their introducing Partner
  (ADR-0046/0049), exactly as the interaction proxy did.

The chapter seeds the ledger through `POST /v1/llm/usage` (the concierge producer
path), so every seeded row is a concierge row — the split is governed by the
concierge dial. Three priced `claude-sonnet-4-6` calls, 1,000,000 input tokens
each at $3.00/Mtok → `computed_cost` 3.0 apiece, one per `key_source` bucket.

## What the test asserts

| Step | Assertion |
|---|---|
| T58.1 | Seed kai/`platform`, sam/`partner`, sam/`collective` priced calls; the ledger holds $9.00 of true cost |
| T58.2 | Policy: `per_caller`, **2× platform markup**, collective + partner markups 0 |
| T58.3 | Kai's platform call bills at 2× true cost (3.00 → **6.00**); true cost stays 3.00 — markup scales the bill, not the cost |
| T58.4 | Sam's BYOK + collective calls bill **0** but surface **6.00 of true cost** (the estimate — never hidden) |
| T58.5 | Totals: **6.00 billed** (real money, not counts), **9.00 true cost** |
| T58.6–7 | Switch to `concierge_cost_allocation: even`, pass-through markup — the 3.00 platform pool splits evenly across the 2 participants → **1.50 billed each**; total billed 3.00 |
| T58.8–9 | A collective-key "tax": raise `collective_key_markup` to 1.0 → sam's collective call now bills **3.00** (BYOK still 0). Raising a markup is all it took — no model change |
| T58.10 | A plain Partner cannot read the distribution (`403`) — ADR-0033 §2 RBAC still gates it |

## What's NOT here

- **Invoicing / payment rails.** The figures are true cost, but who-pays-whom is
  still settled out of band (ADR-0118 §5) — no invoicing.
- **`agent_owner` over seeded rows.** `POST /v1/llm/usage` only writes concierge
  rows (NULL `owner_partner`), so `agent_owner` cost grouping is covered by the
  meter unit tests (`partnerCostSQL` + `computeDistribution`), not here.
- **BYOK rates.** The estimate uses the platform price book (the floor); a future
  ADR may let a BYOK config carry its own negotiated rates.

## Where to go next

- [Billing Reports](./billing-reports.md) — the read-only usage reports + the cost-policy editor this builds on.
- [Multi-Vendor LLM & Partner BYOK](./multi-vendor-byok.md) — where `key_source` comes from.
- [ADR-0118](../architecture/adr/0118-true-cost-distribution-supersedes-interaction-proxy.md) — the decision record.
