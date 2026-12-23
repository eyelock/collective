# ADR-0184: LLM budget caps — pre-flight enforcement on top of the true-cost ledger

**Status:** Proposed
**Implementation:** Not started — design-only
**Date:** 2026-07-21
**Builds on:** ADR-0117 (the `llm_usage` ledger enforcement reads from), ADR-0118 (key-source buckets — which spend a cap governs), ADR-0119 §6 (fail-honest — the refusal style a cap inherits), ADR-0012/0129 (outbox timing — the source of the overshoot bound), ADR-0175 (collective settings store — where cap policy lives)
**Relates:** ADR-0183 (independent — caps are valuable whether or not the proxy ships; enforcement deliberately does *not* live in the proxy, see §Rejected), ADR-0165 (settlement spine — caps are a spend control, not a billing artefact)

---

## Context

The metering pipeline measures honestly and reports richly (ADR-0117/0118: true cost per call, per key-source, distributed per partner), but does not enforce a spend limit. This ADR adds one: a way for a collective or the platform to say "stop at $X this month". Hard pre-flight budget caps are a standard control in commercial LLM gateways, and they extend to spend the fail-closed stance the platform takes on access.

Enforcement must respect what the ledger is: **asynchronous**. `llm_usage` rows land via outbox → logger, seconds after the call. Any enforcement design that pretends spend is synchronously knowable will either lie or couple dispatch to the logger. This ADR designs around the lag instead.

## Decision

**Budgets are policy rows enforced in the gateway, pre-dispatch, against an eventually-consistent rollup of the true-cost ledger. A cap refusal is a fail-honest error, never a silent downgrade. Small overshoot is accepted, bounded, and documented rather than pretended away.**

### 1. What a budget is

A budget row: **scope** (`collective` | `partner` | `agent`), scope id, **key-source filter**, monthly USD limit, and an optional soft-warning threshold (default 80%). Calendar-month periods, UTC, no rollover.

The **key-source filter defaults to `platform`**: the cap governs spend on the platform's key — the money the platform actually fronts. BYOK (`partner`) and collective-key spend is the key-owner's own vendor bill, paid out-of-band; capping it by default would be paternalism, but a collective *may* opt a cap onto those buckets (e.g. an org keeping a lid on its own shared key). The filter reuses ADR-0118's `key_source` values exactly, and inherits that ADR's lockstep test discipline: a new key source must name its cap behaviour or fail the build.

Budget policy lives in the ADR-0175 collective settings store for collective/partner/agent scopes; a platform-global ceiling (the platform protecting its own wallet) is a platform setting gated by the ADR-0150 `platform_model_admins` role and audited per ADR-0164.

### 2. Enforcement point and mechanics

Enforcement happens in the gateway at the one chokepoint every producer already passes: after `resolveLLM` (so the key source about to pay is known) and before `LLMProvider.Complete`. The check walks the applicable budgets (agent → partner → collective → platform ceiling) and refuses if **any** level's period spend has reached its limit — the same "blocked once any level along the path is over" shape as every credible nested-budget design.

Period spend comes from a **gateway-side cached rollup**: `SELECT SUM(computed_cost) … GROUP BY scope, key_source` over the current period's `llm_usage`, refreshed on a short interval (target ≤30s) plus an in-process running estimate of calls dispatched since the last refresh (priced at the resolved model's price-book rate, output tokens assumed at max-tokens — a deliberate overestimate, since the estimate's only job is to close the refresh window, not to bill). The refresh interval and estimator keep the check O(map lookup) on the hot path — dispatch never queries the ledger synchronously.

**The overshoot bound is stated, not hidden:** worst case ≈ (outbox lag + refresh interval) × peak spend rate for that scope. At low volumes this is cents. The bound appears in the budget UI copy ("caps are enforced within ~a minute of real time"), because an honest approximate cap is better than a dishonest exact one — and an exact one is unbuildable on an async ledger without coupling dispatch to the logger.

### 3. Refusal is fail-honest, in the ADR-0119 §6 mould

A capped call fails with a readable, attributed error — "this collective's platform-key LLM budget ($X/month) is exhausted; resets <date>; a collective admin can raise it at <path>" — surfaced exactly where a broken-BYOK-key error surfaces today (`invokeAgent`'s honest-error branch, HTTP 429 on API surfaces). **Never** a silent model downgrade, a silent fallback to another key (that would spend someone else's bucket to dodge a cap — the exact inversion of ADR-0118's semantics), and never a canned answer pretending to be the agent.

### 4. Warnings ride the existing rails

Crossing the soft threshold emits one outbox event per scope per period (`llm.budget_warning`), routed through the ADR-0122 notification model to collective admins / the partner. Cap exhaustion emits `llm.budget_exhausted` likewise. No new delivery machinery; idempotency by (scope, period, event type).

### 5. Per-call cost surfacing

The same enforcement work makes real-time cost visible: the gateway attaches the priced cost of each call (`computed_cost` shape, computed from the price book at dispatch-result time) to the response metadata consumed by the web UI and CLI, and `/v1/me/usage` gains current-period totals against applicable budgets. Callers see money move as it moves — the visibility half of "richer control." (Where ADR-0183's proxy is in play, its `transport_cost_opinion` remains reconciliation-only; the figure shown is always ours.)

## Slices

- **S1 — Policy + read surface:** budget rows in the settings store, admin UI (collective settings; platform ceiling behind ADR-0150 gate), current-period spend-vs-budget on the usage surfaces. Reporting only — ships visible value before any refusal exists.
- **S2 — Enforcement:** cached rollup + estimator, pre-dispatch check, fail-honest refusal, e2e coverage including the any-level-blocks nesting rule and the BYOK-exempt-by-default rule.
- **S3 — Notifications:** warning/exhaustion events through ADR-0122 routing.
- **S4 — Per-call cost metadata** (§5) on responses and `/v1/me/usage`.

## Rejected alternatives

- **Enforcement in the LiteLLM proxy (ADR-0183):** the proxy sees requests, not attribution — it knows nothing of key-source buckets, agent→owner attribution, or distribution policy, and using its budget engine would stand up a second policy store that drifts from ours. Caps are billing-model policy; the billing model lives here. (Also fails outright for any vendor still on `direct` transport.)
- **Synchronous ledger check per dispatch:** couples the hot path to logger/DB latency and still can't see in-flight calls; the cached-rollup + overestimating in-process counter gets strictly better freshness for none of the coupling.
- **Hard-exact caps (reserve/settle per call):** a reservation ledger with two-phase settle against unknowable output-token counts is settlement-spine machinery (ADR-0165 territory) purchased to shave a cents-level overshoot. Not worth it at any current or plausible volume; revisit only if a cap-governed scope's peak spend rate makes the §2 bound material.
- **Capping BYOK spend by default:** it's the caller's own money at their own vendor; the platform's default posture is visibility, not control. Opt-in only.
- **Throttling instead of refusing (degrade to cheaper models near cap):** silent quality change without consent — the exact failure mode ADR-0159 exists to prevent. A cap is a wall, not a dial.

## Consequences

Spend becomes fail-closed like every other resource on the platform, with the enforcement honesty-budget (overshoot bound) stated in the open. One new hot-path check (cache lookup), one rollup query on a timer, budget rows in the settings store, two outbox event types. Independent of ADR-0183 in both directions: ships without the proxy, and the proxy never learns it exists.
