# ADR-0049: Associate capability cost attributes to the introducing Partner

**Status:** Accepted
**Implementation:** Implemented — this PR (Capability #8). The meter's caller-based
distribution query folds an Associate's usage into their introducing Partner via the
`network_membership` edge (`partnerUsageSQL`), unit-tested; the live split is
E2E-covered.
**Date:** 2026-05-26
**Supersedes:** —
**Superseded by:** —

## Context

ADR-0047 makes an Associate a `partners` row whose capability reach is per-Partner
`agent_acls`. So an Associate's agent invocations already flow through the gateway
→ outbox → `interactions` → meter → `usage_aggregates` **keyed to the Associate's
own partner id**, like any Partner's usage. ADR-0033 then distributes collective
cost across Partners per the `cost_distribution_policy`.

But an Associate is a *scoped guest introduced by a Partner*, not an independent
cost-bearing member. The design question: should an
Associate's usage be (a) just logged per-Associate, (b) surfaced to the
introducing Partner as a read-only "my network's usage" view, or (c) **actually
charged to the introducing Partner** through the distribution policy? The call was
**(c)** — the introducing Partner bears their Associates' capability cost.

## Decision

1. **The introducing Partner is the billing principal for their Associates.** When
   the meter rolls up / distributes cost (ADR-0033), an interaction whose caller
   is an **Associate** is attributed to that Associate's **introducer**
   (`network_membership.introducer_partner_id`, `tier='associate'`), not to the
   Associate. Contractors have no capability access, so they generate no such
   cost (FR8/FR78 only).

2. **Attribution resolves at roll-up time over the edge, not at write time.** The
   `interactions`/`usage_aggregates` rows stay keyed to the actual caller
   (preserving a truthful per-actor audit trail and the existing meter pipeline);
   the *introducing-Partner* view is a resolution layer the meter applies when
   producing the per-Partner distribution. An Associate with no current edge
   (e.g. just-promoted to Partner) bills as themselves.

3. **The Partner sees what their network consumes.** The same edge resolution
   powers a "my network's usage" read for the introducing Partner — the
   transparency half of charging them.

## Consequences

- **No change to the hot path.** The gateway/logger/meter ingestion is untouched;
  attribution is a query-time join (`usage_aggregates` → `network_membership`),
  so it cannot drop or double-count interactions and is reversible if the policy
  changes.
- **Truthful audit, Partner-level billing.** Per-actor interactions remain exact
  (who really called what), while cost lands on the responsible Partner —
  matching "the collective owns the Partner↔member relationship end-to-end"
  (ADR-0047/0048).
- **Edge is load-bearing for billing**, so its lifecycle (graduate/revoke/dissolve
  on promotion) must keep `introducer_partner_id` accurate — which the ADR-0047
  transitions already do.
- **Extends, does not supersede, ADR-0033** — the distribution *policy* is
  unchanged; this only re-points an Associate's contribution to their introducer
  before the policy runs.

## Alternatives considered

- **(a) Log only, no rollup.** Rejected — gives the introducing
  Partner no visibility or responsibility for usage they enabled.
- **(b) Read-only "network usage" view, Associate still bills as self.** Rejected —
  surfaces the number but leaves cost on a scoped guest who has no billing
  relationship with the collective.
- **Re-key `usage_aggregates` to the introducer at write time.** Rejected — it
  destroys the per-actor audit trail, complicates the meter's idempotent
  projection, and is irreversible; the query-time join is strictly safer.

## References

- ADR-0033 (cost-distribution model + billing RBAC — the policy this feeds),
  ADR-0047 (the `network_membership` edge + Associate tier), ADR-0048 (identity)
- PRD FR46/FR47 (cost roll-ups + distribution), and the Capability #8
  requirement for "metering/logging/configuration between Partner and contractor"
- `services/meter` (roll-up + distribution), `infra/docker/postgres-init.sql`
  (`network_membership`, `usage_aggregates`)
