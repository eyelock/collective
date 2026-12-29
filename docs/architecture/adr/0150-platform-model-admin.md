# ADR-0150 — Platform model admin: a cross-collective role for LLM catalogue mutation

**Status:** Accepted
**Implementation:** Done — migration, gateway store/handlers, web handlers/templates, tests. Decision 8 (default run limits) is not built.
**Date:** 2026-07-02
**Amended:** 2026-12-21 (decisions 2 and 3): a grant belongs to one account in one collective, and no migration grants the role. 2026-12-28 (decision 8, ADR-0194): the role also sets the platform's default run limits.
**Builds on:** ADR-0149 (retire-llm-model — the mutation this gates), ADR-0119 (catalogue), ADR-0015 (RBAC schema — the model this deliberately does NOT extend), ADR-0103/0104 (realm-per-collective multi-tenancy — the reason a normal role can't do this)
**Supersedes:** ADR-0149 §Decision 4 ("gated by the existing `integration:manage` permission, no new role") — that was an explicit, accepted-as-temporary scope decision; this ADR is the "revisit if a platform-operator role is ever introduced" it anticipated.

---

## Context

ADR-0149 shipped model retirement gated by `integration:manage` — the same collective-scoped permission that gates a collective's own default-model picker. This ADR gives catalogue mutation a dedicated role rather than an env-var allowlist.

Doing that ran into a structural fact about this codebase's RBAC, confirmed by direct inspection before designing anything:

- Every `role_assignments` row carries a **`NOT NULL collective_id`**, and the enforcement query (`HasPermission`, `services/registry/rbac_store.go`) hard-filters on exactly one collective, resolved from the caller's JWT. There is no row shape today that means "valid in every collective" — `roles.collective_id IS NULL` only makes a role *definition* reusable across collectives, it says nothing about a *grant* crossing collectives.
- **Identity itself doesn't cross collectives.** Realm-per-collective (ADR-0103/0104) means the same human has a *different* `partner_id` and a separate Keycloak account per collective they belong to, with no linking row anywhere in the schema. "Grant the maintainer the platform role" isn't a single grant under the current model — under `partner_id`, it isn't even a single identity.
- The closest existing precedent for "the very first admin of anything" is `tools/provision-partner` granting the first `collective.admin` via a direct SQL transaction, deliberately outside the in-app RBAC-gated API — because by definition nobody holds the permission yet to authorize it through the normal path. There's no in-app "break glass" pattern to copy for a *cross-collective* actor; the single-collective bootstrap shape is the template.

Building a fully general cross-collective RBAC primitive (nullable `collective_id` + new `scope_type` in `role_assignments`, or a dedicated platform-realm login) was considered and explicitly scoped down: the ask is to gate *model editing specifically*, not to stand up a general-purpose platform-admin system with its own UI, permission catalogue, and audit surface. That's a bigger, separately-justified project if it's ever needed.

## Decision

**1. A new, narrow, single-purpose table — `platform_model_admins` — not an extension of `role_assignments`.**

```sql
CREATE TABLE platform_model_admins (
  id          UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  username    TEXT NOT NULL UNIQUE,
  granted_at  TIMESTAMPTZ NOT NULL DEFAULT now(),
  granted_by  TEXT NOT NULL DEFAULT ''  -- '' for the migration-seeded bootstrap row
);
```

No `collective_id` column at all — that's the point. This is deliberately *not* a general "platform admin" or "superadmin" role; it gates LLM catalogue mutation and, under decision 8, the platform's default run limits, and nothing else *(amended 2026-12-28)*. A broader primitive, if ever needed, is a separate future ADR — this one intentionally does not try to solve that larger problem.

**2. Keyed by account — `(collective_id, partner_id)` — not by username.** *(Amended 2026-12-21.)* A grant belongs to one partner row in one collective, and the gate matches the collective and partner id of the caller's token. A username is only unique within one collective, so it does not identify a person across collectives. The role itself stays platform-wide: the key says which account holds it, not where it applies. Someone who administers from two collectives holds two grants. A composite foreign key to `partners` (ADR-0067) removes a grant with its account. The DDL above is the original shape; `20261221223306_platform_model_admins_by_account.sql` replaces `username` with the two ids.

**3. Bootstrapped by an explicit operator command.** *(Amended 2026-12-21.)* No migration grants the role, so a fresh install has no platform model admin. An operator grants the first one with `provision-partner platform-admin --collective-slug <slug> --username <name>`, direct SQL in the same way as the first `collective.admin`, with an audit row (ADR-0164). Development and e2e stacks run that command for `kai` in `c0` from their own seed step. On upgrade, the earlier seeded grant is removed, and another grant is carried over only when exactly one partner has its username ([upgrade note](../../runbooks/lifecycle/provision-partner.md)).

**4. Self-service grant/revoke once bootstrapped, gated on itself.** `GET/POST /v1/platform/model-admins` and `POST /v1/platform/model-admins/{collective_id}/{partner_id}/revoke` are all gated by `requirePlatformModelAdmin` — only a current platform model admin can view or change the list. The web layer reads the list-endpoint's status code directly as the membership signal (`200` = admin, sees the list; anything else = not an admin) rather than adding a separate `/me` check. There is always one active holder *(amended 2026-12-24)*: revoking, deactivating or purging the only holder who is not deactivated is refused, because that would lock everyone out with no in-app recovery, and getting back in would again take the operator command. A deactivated holder does not count, their grant can be revoked, and the list marks them as deactivated.

**5. Replaces, not augments, `integration:manage` on the three catalogue-mutation endpoints.** `handleRetireLLMModel`, `handleUnretireLLMModel`, and `handleSetModelReplacement` (ADR-0149) now check `requirePlatformModelAdmin` only — `integration:manage` no longer runs on this path at all. `SetCollectiveLLMDefault` (picking a collective's own default *from* the enabled catalogue) is unchanged and still gated by `integration:manage` — that's a genuinely per-collective action, distinct from mutating the shared catalogue itself.

**6. UI: the Models tab degrades to fully read-only for a non-platform-admin, even a collective admin.** `CanManageRetirement` (the template flag ADR-0149 introduced) now comes from `.IsPlatformModelAdmin`, not a hardcoded `true` — a collective admin who isn't a platform model admin sees the catalogue and the retired-models section with no action buttons, plus a note explaining the missing role. A platform model admin additionally sees a "Platform model admins" management card (list + grant form naming a username and collective + per-row revoke) on the same tab — no separate console page for this narrow a feature.

**7. The same gate also covers adding a brand-new model, closing the "only migrations can add a model" gap.** `POST /v1/llm/models` (`handleCreateLLMModel`) creates the `llm_models` row and its initial `llm_price_book` rate together in one transaction (a request with no rates adds a model with no price, [ADR-0119's amendment](./0119-provider-adapter-multi-vendor-byok.md)) and is gated by `requirePlatformModelAdmin`, the identical check used for retire/replace. It refuses (409) if `(vendor, model)` already exists, so it can never be used to silently reprice a live model — that stays a deliberate migration action (`collective-llm-models` skill). The admin Models tab gets a matching "Add a model" form, visible under the same `.IsPlatformModelAdmin` gate as the rest of the tab's management controls. A single-model add now goes through the UI by default; a migration is reserved for bulk/scripted seeding.

**8. The role also sets the platform's default run limits** (ADR-0194 §2). *(Added 2026-12-28.)* This widens the role for run limits only. It grants no other platform-wide power, and it is not the general primitive described above, which is still a separate future ADR.

## Consequences

**Positive**
- Gates catalogue mutation with a dedicated role, without inventing a general RBAC extension or a new login system — proportionate to the actual ask.
- Bootstrap and self-service both mirror existing, already-understood patterns in this codebase (`tools/provision-partner`'s direct-SQL first-grant; the list-endpoint-as-membership-check avoids a bespoke `/me` route).
- Fail-closed by construction: only a stored grant for the caller's collective and partner id passes, gateway hiccup on the web side degrades to "not an admin" (read-only), last-admin revoke is refused.

**Costs / deferred**
- **One grant per account.** *(Amended 2026-12-21.)* An operator who works from several collectives needs a grant for each account. The audit trail's `actor` is still the username (ADR-0164); grant and revoke rows also record the collective and partner ids.
- **This is explicitly not a template to copy for the next platform-wide need.** If another feature needs cross-collective gating, resist reflexively adding another single-purpose table — that's how you end up with five ad hoc admin lists instead of one real primitive. Revisit the "real RBAC primitive" option (nullable `collective_id` / new `scope_type`, or a dedicated platform realm) once there's a second concrete consumer, not before.
