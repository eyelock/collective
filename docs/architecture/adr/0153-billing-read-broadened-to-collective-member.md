# ADR-0153 — `billing:read` broadened to `collective.member` (non-admin Partners can read, not configure, billing)

**Status:** Accepted
**Implementation:** Implemented — migration `tools/migrate/migrations/20260704120000_collective_member_billing_read.sql` grants `billing:read` to the baseline `collective.member` role; e2e chapters 17/22/58 updated to the new expected status codes.
**Date:** 2026-07-04
**Builds on:** ADR-0033 §2 (`collective.admin` billing RBAC — the read/configure split this narrows), ADR-0118 (true-cost distribution — the `/v1/distribution` payload this now reaches every Partner), ADR-0099 (relationship-scoped associate visibility — precedent for symmetric Partner-facing visibility rules)
**Supersedes:** ADR-0033 §2's admin-only grant of `billing:read` (its `billing:configure` half is untouched, and ADR-0118's "§2 stands unchanged" note is now superseded on the read half only)
**Relates:** #327

## Context

`GET /v1/distribution` (services/meter) and `GET /v1/billing/policy` (services/registry) both gate on `billing:read`, which ADR-0033 granted only to the `collective.admin` role. `collective.member` — the baseline role every Partner holds (`tools/migrate/migrations/20260606101600_collective_member_role.sql`) — never received it, in the baseline migration or any migration since.

This did not match the product's stated intent. `services/web/handlers_costs.go`'s header comment says *"Every Partner sees the collective TOTAL spend... shared transparency"*, and `TestHandleCosts_nonAdminPrivacy` asserts a non-admin still sees the shared collective summary, against a fake meter stub. Without the grant, non-admin Partners receive 403 from `/v1/distribution` and `/costs` shows a holding state (issue #327).

## Decision

Grant `billing:read` to `collective.member` via a new migration (ADR-0053: migrations are never edited in place). `billing:configure` is untouched — it stays exclusive to `collective.admin`.

This is the simplest of two options considered (see below): everyone who can read billing now sees the **same, full** `/v1/distribution` and `/v1/billing/policy` responses admins always saw. There is no new "totals-only" projection.

### What actually becomes visible to every Partner

`/v1/distribution`'s `partners` array carries each Partner's `partner_id`, `username`, `interactions`, `cost`, and `true_cost` (see `services/meter/distribution.go`), not just the collective aggregate, so `billing:read` covers the per-Partner breakdown. This follows ADR-0099's precedent of symmetric Partner-facing visibility (no directory bypass for anyone) rather than inventing a narrower carve-out.

`GET /v1/billing/policy` exposes only the collective's distribution method/markup configuration — no per-Partner data — so its broadening is uncontroversial.

`GET /v1/usage/cost` (services/meter, also `billing:read`-gated) exposes collective-wide spend by `(vendor, model)` — again no per-Partner breakdown — equally uncontroversial.

## Alternatives considered

- **Split `/v1/distribution` into a public totals-only response and a `billing:read`-gated full response.** More faithful to "everyone sees the total, nobody sees another Partner's row unless admin" as literally stated in `handlers_costs.go`. Rejected for this slice: it requires a second response shape, a second registry check point, and reworking every consumer (web, CLI, e2e) that currently expects one shape from `/v1/distribution`. Broadening the existing gate is the minimal fix for #327.
- **Leave `billing:read` admin-only and fix only the web copy** (distinguish "not deployed" from "not authorized" in the holding-state message). Rejected: it doesn't deliver what the code/tests already assume — non-admins genuinely seeing shared totals — it only makes the 403 legible instead of fixing it.

## Consequences

- Every Partner (`collective.member`) can now call `GET /v1/distribution`, `GET /v1/billing/policy`, and `GET /v1/usage/cost` successfully. `billing:configure` (`PUT /v1/billing/policy`) remains `collective.admin`-only — no change to who can edit the cost-distribution policy.
- `/costs` (services/web) now renders real collective totals for non-admins once the meter has data, instead of a holding state.
- e2e chapters 17, 22, and 58 (`tests/e2e/17-billing-reports.sh`, `tests/e2e/22-billing-admin-rbac.sh`, `tests/e2e/58-true-cost-distribution.sh`) updated: Sam (the standard non-admin persona) now asserts `billing:read` = True / 200 on read endpoints, while still asserting 403 on `billing:configure`/`PUT /v1/billing/policy`.

## References

- Issue #327
- [ADR-0033 — cost as a live interaction-count proxy + billing RBAC](./0033-cost-distribution-model-and-billing-rbac.md) — §2's admin-only `billing:read` narrowed here
- [ADR-0118 — true-cost distribution supersedes the interaction-count proxy](./0118-true-cost-distribution-supersedes-interaction-proxy.md) — the `/v1/distribution` payload this ADR's visibility change now reaches
- [ADR-0099 — relationship-scoped associate visibility](./0099-relationship-scoped-associate-visibility.md) — precedent for symmetric Partner-facing visibility
- [ADR-0053 — database migrations with goose](./0053-database-migrations-with-goose.md) — never edit a shipped migration
