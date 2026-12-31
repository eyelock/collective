# ADR-0037: Services enforce RBAC by asking the registry, not by reading `role_assignments` locally

**Status:** Accepted
**Implementation:** Implemented — the meter's `GET /v1/distribution` (billing:read) was the first non-registry consumer, forwarding the caller's token to the registry's `/v1/permissions/check`; the gateway joined via the ADR-0087 `permissionChecker` seam (`services/gateway/ticket_authz.go`). No `role_assignments` reads remain outside the registry.
**Date:** 2026-05-25
**Supersedes:** —
**Superseded by:** —

## Context

ADR-0015 established that authorization is by **permission slug**, and that the role/permission schema in Postgres is the single source of truth. In Phase 2 the only service performing permission checks was the **registry** itself, which owns the RBAC tables and exposes `GET /v1/permissions/check` (used by the W0 E2E and the workspace handlers).

Phase 3 introduces the first **non-registry** endpoint that must gate on a permission: the meter's `GET /v1/distribution` returns per-Partner cost and must require `billing:read` (ADR-0033). The meter already holds a `*pgxpool.Pool` to the shared database, so it *could* run the `HasPermission` `EXISTS` query itself. That raises the question: where does RBAC enforcement live for a service that isn't the registry?

The options:

1. **Duplicate the SQL** — the meter runs its own `role_assignments`/`role_permissions`/`permissions` join.
2. **Ask the registry** — the meter calls `/v1/permissions/check`, forwarding the caller's bearer token.
3. **Leave it ungated** — match the existing `/v1/usage` posture (any authed Partner, whole collective).

## Decision

**A service that needs an authorization decision asks the registry for it** — it does not read the RBAC tables directly, even when it shares the database.

Concretely, the meter calls `GET /v1/permissions/check` via the shared `libs/svcclient` (ADR-0029), **forwarding the caller's own partner JWT** as the bearer token (the same token the meter just verified on the inbound request, ADR-0031). The registry validates the token, resolves the collective from it, and answers `{allowed: bool}` for the requested `(partner_id, permission, scope_type, scope_id)`.

- The RBAC join SQL exists in **exactly one place** (`pgxRBACStore.HasPermission`). When the schema or the check semantics change, there is one call site to update, not N.
- It honours ADR-0015's spirit ("the schema is the only source of truth") by keeping the *interpreter* of that schema singular, not just the schema.
- Token **forwarding** (not minting) keeps the trust model unchanged from ADR-0031: the meter asserts nothing it wasn't already handed; the registry re-verifies.
- On a registry error the meter **fails closed** (`502`, no distribution returned) — an unreachable authority is never an implicit allow.

We accept the cost: one extra intra-cluster HTTP hop per `/v1/distribution` call. Distribution is a low-frequency Admin/report endpoint, so this is immaterial; if a hot path ever needs per-call checks, that is a separate decision (e.g. a cached/batch check), not a reason to scatter the SQL now.

## Alternatives considered

- **Duplicate the `HasPermission` SQL in the meter.** Rejected: it puts security-critical join logic in a second service that can drift from the registry's — exactly the kind of foundational shortcut we avoid. The "shared database" is a Phase-2 convenience (services will own their tables long-term); building authorization on top of it would entrench the coupling.
- **Leave `/v1/distribution` ungated like `/v1/usage`.** Rejected: cost (counts × an Admin-set multiplier) is the billing surface FR46/ADR-0033 deliberately gate on `billing:read`. (`/v1/usage` reports counts, not cost, so its posture does not carry over.)
- **Mint a service call-token (ADR-0032) instead of forwarding the partner token.** Deferred: call-tokens are for asserting a *caller* identity on service-initiated work (e.g. notifier dispatch). Here the work is on behalf of a present, authenticated Partner whose token is in hand — forwarding is simpler and sufficient.

## Consequences

- A reusable pattern: the next service needing a permission check follows the meter — `libs/svcclient` + forwarded token + `/v1/permissions/check`, fail-closed.
- The meter gains a `REGISTRY_URL` dependency (defaulted for dev/compose). Its unit tests cover the pure split (`computeDistribution`); the authz wiring + SQL are E2E-covered against the booted stack (meter coverage strategy).
- The registry's `/v1/permissions/check` is now a load-bearing inter-service endpoint, not just a test/UX helper — its contract is depended upon and should be treated as such.

## References

- ADR-0015 (permission-slug RBAC), ADR-0029 (`libs/svcclient`), ADR-0031 (token verification / trust boundary), ADR-0033 (cost-distribution model + `billing:*`)
- PRD FR46

## Amendment: who sees usage and agent analytics

`GET /v1/usage` and `GET /v1/analytics/agents` on the meter are scoped to the caller. Where the text above calls `/v1/usage` ungated or open to the whole collective, this amendment applies instead.

- **Decided 2026-12-28:** an agent owner sees usage and analytics for the agents they own, and an admin sees them for every agent in the collective, on `/v1/usage` and `/v1/analytics/agents`.
- **Decided 2026-12-31:** in `/v1/usage` a member also sees their own calls to other members' agents, and collective-owned agents (no individual owner) are visible to every member.

"Admin" is the permission slug `collective:admin` (ADR-0088), never a role name. The meter asks the registry for it as this ADR decides, and returns `502` with no rows when the check fails.
