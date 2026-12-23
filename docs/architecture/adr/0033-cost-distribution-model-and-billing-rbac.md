# ADR-0033: Cost as a live interaction-count proxy + `collective.admin` billing RBAC

**Status:** Accepted
**Implementation:** In progress — schema (`cost_distribution_policy`) + RBAC (`collective.admin` role, `billing:*` permissions, founding-admin seed) landed; registry policy API (`GET`/`PUT /v1/billing/policy` behind `billing:read`/`billing:configure`, via the `billingStore` seam) landed; meter `distribute()` endpoint and the web Admin UI follow as their own slices.
**Date:** 2026-05-24
**Supersedes:** —
**Superseded by:** —

## Context

Phase 3 capability #6 (billing intelligence) carries two PRD requirements:

- **FR46** — *the Admin can configure how costs are distributed across Partners within the collective.*
- **FR47** — *roll-up reports per Partner, per Agent, per Skill, per Collective, per time period.* (The roll-up dimensions land separately in the meter; `week`/`month`/`collective` group-by modes and per-Skill = agent-aliased.)

FR46 forces two modelling decisions before any code:

1. **What is "cost"?** The platform has no money in it — no LLM token accounting, no invoicing, no payment rails. The meter projects `usage_aggregates` as *interaction counts only* (see Tutorial 17 / the C6 read-only billing reports), explicitly deferring "cost projection" to Phase 3.
2. **Who is the "Admin", and how is that authority expressed?** RBAC (ADR-0015) checks **permission slugs**, never role slugs, and the schema supports `collective`-scoped role assignments — but Phase 2 shipped only two **workspace**-scoped system roles (`workspace.owner`, `workspace.co_admin`) and **no collective-scoped role and no billing permission exists**.

We need a model that satisfies FR46 honestly without inventing a billing subsystem the product doesn't yet have, and an authorization story that fits the existing RBAC grain rather than special-casing billing.

## Decision

### 1. Cost is a *live, recomputed* interaction-count proxy — never a stored ledger

Cost is **derived on read**: `interaction_count × unit_cost`, recomputed from `usage_aggregates` each time a report or distribution is requested. We do **not** persist per-Partner cost rows, balances, or invoices. This keeps the meter's projection (counts) the single source of truth and means NFR32's 24-hour freshness is satisfied for free — there is no second aggregate to age.

A collective configures the proxy + the split via **one policy row** (`cost_distribution_policy`, keyed by `collective_id` so there is exactly one per collective):

| Column | Meaning |
|---|---|
| `method` | how the collective total is split: `even` \| `usage_proportional` \| `agent_owner` |
| `unit_cost` | `NUMERIC(12,4)` — the per-interaction proxy multiplier (currency-units per interaction) |
| `currency` | display currency (default `USD`) |
| `updated_by` / `updated_at` | audit of the last Admin change |

`distribute()` (a later slice) reads this row + `usage_aggregates` and computes the split live:

- `even` — collective total ÷ number of participating Partners
- `usage_proportional` — pro-rata by each Partner's `interaction_count`
- `agent_owner` — attribute each interaction's cost to the owner of the agent it hit

No per-Partner weights/shares table. The Admin chooses a **strategy**, not hand-entered numbers — the simplest schema that satisfies "configure how costs are distributed" and the one we can compute deterministically from data we already have.

### 2. A `collective.admin` system role carries `billing:*`; billing is collective-scoped

- Two new permission slugs: **`billing:read`** (view roll-ups + the policy) and **`billing:configure`** (edit the policy). Per ADR-0015, handlers will check these slugs, never the role name.
- A new **system role `collective.admin`** (`collective_id IS NULL`, available to every collective) is granted exactly the `billing:*` permissions. It is assigned at **`scope_type = 'collective'`** (`scope_id` = the collective's own id), the first real use of the collective scope that has been schema-ready since Wave 0.
- `billing:*` is **excluded from `workspace.owner`/`workspace.co_admin`** — those are workspace-scoped roles and billing is a collective concern. (Without the exclusion, `workspace.owner`'s "every permission" grant would sweep billing in; it would be inert at workspace scope but semantically wrong.)
- **Founding admin = `kai`**, seeded as `collective.admin` on the collective so a fresh stack has exactly one Partner who can configure distribution. Further grants go through the existing `/v1/roles/assign` endpoint — no new grant machinery. A collective provisioned later gets its first `collective.admin` from `provision-partner direct --collective-admin`.

## Alternatives considered

- **Explicit per-Partner shares** (a `cost_distribution_share` child table, weights summing to 100). More faithful to a literal reading of "configure how", but heavier: share-sum validation, membership-drift handling, and a second table to keep consistent — over-built for a proxy that has no real money behind it. Rejected for the foundational slice; a future ADR can supersede this if explicit shares are ever needed.
- **Store computed costs** (a `partner_cost` aggregate the meter projects). Rejected: a second aggregate to age and reconcile, duplicating the counts that are already authoritative, for no gain over live recompute at current data volumes.
- **A dedicated `billing.admin` role** scoped only to billing. Rejected in favour of a broader `collective.admin` that future collective-wide settings can also hang off — billing is its first responsibility, not its only conceivable one.
- **A `billing:admin` single permission** instead of read/configure. Rejected: read-vs-configure is a real boundary (a Partner may see roll-ups without editing the policy), and the platform's permission vocabulary is otherwise verb-grained.

## Consequences

- **Schema-only here.** No store, no endpoint, no behaviour change ships in this slice — `make build`/`make test` are unaffected; the seed + RBAC are exercised by E2E against a booted stack.
- **`collective.admin` is the first collective-scoped role in production seed data.** It validates the Wave 0 collective-scope path end-to-end (assign → `HasPermission` → revoke) for later collective-wide features to reuse.
- **Cost figures are advisory, not authoritative.** Because cost is a proxy with an Admin-set multiplier, reports must be presented as estimates, not invoices. When real token/£ accounting arrives, it supersedes this ADR rather than extending it.
- **`unit_cost` default is `0`.** A collective that never configures a policy sees zero cost, not an error — distribution degrades gracefully to "counts only", matching today's behaviour.

## References

- PRD FR46, FR47, NFR32
- ADR-0014 (tenant isolation), ADR-0015 (permission-slug RBAC), ADR-0030 (repository seam — the policy store will follow this pattern)
- Tutorial 17 (the read-only billing reports this builds on)
