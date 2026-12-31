# ADR-0118 — True-cost distribution supersedes the interaction-count proxy

**Status:** Accepted
**Implementation:** Implemented — the meter distribution engine sums `Σ computed_cost` over the `llm_usage` ledger; `cost_distribution_policy` drops `unit_cost` and gains `markup_multiplier` + per-key-source `collective_key_markup`/`partner_key_markup` + `concierge_cost_allocation`; registry policy API, web Cost-policy editor + read-only `/costs` true-cost view, CLI verbs, and a new e2e chapter all flipped. ADR-0117 + ADR-0119 have shipped, satisfying the data-gate and supplying the `key_source` signal.
**Date:** 2026-06-20
**Builds on:** ADR-0117 (the `llm_usage` ledger this consumes), ADR-0040 (usage-aggregate rollup surfaces), ADR-0049 (associate cost attribution — the caller-pays lineage), ADR-0094 §6 (cost follows the caller)
**Supersedes:** **ADR-0033 §1** (cost as a live interaction-count proxy). ADR-0033 **§2** (billing RBAC — `collective.admin`, `billing:read`/`billing:configure`, founding-admin seed) **stands unchanged** and still gates this.

> **Amended on acceptance (2026-06-23):** §2 and §4 were generalised from "one `markup_multiplier` + BYOK-exclusion" to **per-key-source markup buckets** — collective- and partner-key usage are *billable-at-zero buckets*, not hard exclusions, so recovering or taxing them later is a configuration value change, not a model change. The decision (true cost replaces the proxy; settlement stays out of band) is unchanged.

> **Amended (2026-12-29, [#326](https://github.com/eyelock/collective/issues/326)): a usage record can name the collective as payer.** `llm_usage.payer = 'collective'` marks spend the collective chose to pay for (today, the skill and agent eval runs members start, ADR-0156 §4). Its cost is shared evenly under every `method` (§1) and every `concierge_cost_allocation` (§3), at the markup of the key that paid (§2). "Evenly" is among the members the period's usage is attributed to, as for the `even` method; with none, it is reported as unattributed.

---

## Context

ADR-0033 made cost an **advisory** proxy — `interaction_count × unit_cost`,
recomputed live from `usage_aggregates` — because the platform had no token
accounting. It said in as many words that *"when real token/£ accounting arrives,
it supersedes this ADR rather than extending it."* ADR-0117 now captures real
per-call cost in the `llm_usage` ledger. This ADR is that supersession:
distribution stops counting interactions and starts summing real money.

It is drafted **now, as a design draft**, deliberately ahead of one of its
inputs. The flip forces two questions the proxy never had to answer — **margin**
(does a collective bill members raw vendor cost, or cost-plus?) and **BYOK**
(when a call ran on a partner's own vendor key, who bore the cost?). The BYOK
half is detailed by the forthcoming provider/BYOK ADR (0119); capturing the
supersession here keeps it designed rather than hand-waved, and pins exactly what
that ADR must supply (a per-row key-attribution signal — §4).

## Decision

### 1. The distribution basis flips from count to true cost

The collective total for a period is `Σ computed_cost` over the `llm_usage`
ledger (ADR-0117), not `Σ interaction_count × unit_cost`. ADR-0033's three
methods survive — they now split **real money**:

- **`usage_proportional`** — each Partner bears what their calls actually cost.
  Under true cost this is near-identity, and the most honest default.
- **`even`** — total true cost split evenly across participating Partners (the
  co-op solidarity model).
- **`agent_owner`** — each row's cost attributes to the agent's `owner_partner`,
  now precise per-row (every ledger row carries it).

### 2. `unit_cost` retires; per-key-source markup buckets replace it

The proxy multiplier `cost_distribution_policy.unit_cost` is removed. In its
place, **each `key_source` (ADR-0119) is a billable bucket with its own markup** —
a row's bill is its `computed_cost ×` the multiplier for the key that paid the
vendor:

- `markup_multiplier NUMERIC NOT NULL DEFAULT 1.0` — the **platform-key** bucket
  (the cost the platform fronted, the recoverable one). `1.0` = pass-through
  cost-sharing (the default — a Collective is a true cost-sharing co-op); `>1.0`
  recovers platform/ops overhead.
- `collective_key_markup NUMERIC NOT NULL DEFAULT 0.0` — the **collective
  shared-key** bucket (§4).
- `partner_key_markup NUMERIC NOT NULL DEFAULT 0.0` — the **partner BYOK** bucket
  (§4).

Modelling every key_source as a bucket-with-a-rate (rather than a hard
include/exclude) is deliberate: a Collective that later wants to recover or tax
collective-/own-key usage changes a **value**, not the model — no new ADR, no
schema change. The defaults (`1.0 / 0 / 0`) change no one's bill and keep the
pass-through co-op the baseline.

### 3. Collective-borne overhead — a configurable dial (even or per-caller)

Concierge-discovery rows carry `NULL` `owner_partner` by construction (ADR-0117
§5) but **do** keep `caller_partner`, so they can be allocated either way — and
collectives differ, so this is a policy choice, not a hardwired rule. A new
`concierge_cost_allocation` (`even` \| `per_caller`, **default `even`**) on the
policy decides:

- **`even`** — the discovery pool splits evenly across active Partners;
  discovery is shared infrastructure and a heavy browser isn't penalised. The
  co-op default.
- **`per_caller`** — each discovery row's cost attributes to the Partner who
  triggered it (the recorded `caller_partner`); a collective that wants browsers
  to carry their own discovery cost can opt in.

This is a separate dial from the `method` that splits agent-attributable cost
(§1), because collective-borne rows have no owner for `agent_owner` to bite on.

### 4. Collective- and partner-key rows are billable-at-zero buckets, always shown as true cost

When a call ran on a **collective's own shared key** or a **Partner's own (BYOK)
key**, that party already paid the vendor out of band; re-billing it through the
collective at full cost would double-charge them. So both buckets **default to a
markup of 0** (§2) — they bill **nothing** today. But we never hide them: every
such row is still priced (its `computed_cost`, ADR-0117) and surfaces as **true
cost** beside the billed figure — "this is what your own-/collective-key usage
effectively cost" — so a Partner sees real consumption even when the collective
bills nothing for it. The figure is an **estimate** because the platform price
book may not match the party's negotiated vendor rate (ADR-0119 may let a BYOK
config carry its own rates to tighten it; the price-book estimate is the floor).

Because these are *buckets with a rate*, not exclusions, a Collective that wants
to recover collective-key cost, or levy a small platform fee on BYOK, sets
`collective_key_markup` / `partner_key_markup` above `0` — a configuration value
change, not a model change. Only **platform-key** rows bill at the recoverable
`markup_multiplier` by default; collective and partner default to 0.

The per-row `key_source` signal (platform vs collective vs partner) rides each
`llm_usage` row from ADR-0119 (shipped). Existing rows are platform-key by
definition, billed normally.

### 5. Figures become true cost — but settlement stays out of band

This makes the **numbers** real, not the collection. The platform still has no
invoicing or payment rails (ADR-0033's premise is unchanged on that point); true
cost replaces the advisory proxy in every roll-up, but who-pays-whom is still
settled outside the system. If the product ever needs invoicing, that's its own
ADR.

### 6. Cutover is data-gated and reversible during transition

The flip is inert until the ledger holds data for the period. During the
transition, reports may show the ADR-0033 proxy and true cost **side by side** so
a collective can sanity-check the change before the proxy view retires. This ADR
cannot be **Accepted** until ADR-0117 has shipped and the ledger is trusted.

## Alternatives considered

- **Never flip distribution — layer true cost only into reports.** That's
  exactly ADR-0117's visibility-only stance; this ADR exists *because* leaving
  distribution on an advisory count once real cost is known is dishonest.
- **Pass-through only, no markup capability.** Rejected — some collectives must
  recover ops cost; a `DEFAULT 1.0` multiplier costs the co-op nothing and keeps
  pass-through the baseline.
- **Redistribute BYOK cost too (treat the key as the collective's).** Rejected —
  double-charges the Partner who already paid the vendor; BYOK's whole point is
  that the Partner bears their own vendor cost.
- **Hardwire a single concierge-overhead rule.** Rejected — collectives differ;
  even-split is the co-op default but per-caller is a legitimate choice, so it's
  a dial (§3), not a fixed rule.
- **Hide BYOK usage entirely** since the collective bills nothing for it.
  Rejected — a Partner still wants to see what their own-key consumption cost; a
  zero-charge line item with an estimate (§4) is honest, an omission isn't.

## Consequences

- **ADR-0033 §1 is retired; §2 stands.** The `collective.admin` role and
  `billing:read`/`billing:configure` still gate the policy and the reports
  unchanged. The policy row gains `markup_multiplier`, `collective_key_markup`,
  `partner_key_markup`, and `concierge_cost_allocation`, and drops `unit_cost`.
- **Hard dependency on ADR-0117 (satisfied).** True-cost distribution is
  meaningless without the ledger; 0117 has shipped, so this ADR is Accepted.
- **Dependency on ADR-0119 (satisfied).** The per-row `key_source` signal (§4)
  ships with 0119; collective- and partner-key buckets bill at their markup
  (default 0). Pre-0119 rows are platform-key by definition and bill normally.
- **No payment rails added.** Real cost in, settlement still out of band — a
  deliberate boundary, owned by a future ADR if ever needed.

## References

- PRD **FR46** (configure cost distribution), **FR47** (roll-ups), **NFR32** (freshness)
- [ADR-0033 — cost as a live interaction-count proxy + billing RBAC](./0033-cost-distribution-model-and-billing-rbac.md) — **§1 superseded here; §2 stands**
- [ADR-0117 — true cost metering: the `llm_usage` ledger](./0117-true-cost-metering-llm-usage-ledger.md) — the cost source this consumes
- [ADR-0040 — usage-aggregate engagement-level + per-agent analytics](./0040-usage-aggregate-engagement-level-and-per-agent-analytics.md) — the rollup/report surfaces
- [ADR-0049 — associate cost attribution to the introducing Partner](./0049-associate-cost-attribution-to-the-introducing-partner.md) and [ADR-0094 §6](./0094-collective-owned-agents.md) — the caller-pays lineage true cost inherits
- [ADR-0119 — provider-adapter / multi-vendor + BYOK](./0119-provider-adapter-multi-vendor-byok.md) — supplies the per-row `key_source` signal (§4)
