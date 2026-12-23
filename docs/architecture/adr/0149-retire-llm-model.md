# ADR-0149 — Retire an LLM catalogue model, with an independent replacement pointer

**Status:** Accepted
**Implementation:** Done — migration, gateway store/handlers, web handlers/templates, tests.
**Date:** 2026-07-01
**Builds on:** ADR-0119 (provider adapter, multi-vendor selection, BYOK — the catalogue and picker/rate-table plumbing this rides), ADR-0095 (reversible soft-hide precedent — agent hide/unhide is the UX shape this mirrors), ADR-0117 (true-cost metering / price book — explicitly untouched by this change)
**Relates:** admin Models tab (`/admin#models`)

---

## Context

`llm_models` (ADR-0119 §2) is the platform-global catalogue every model picker and rate-card table reads from (`ListLLMModels`, one query, five call sites). It has always had an `enabled` flag, but no UI ever exposed it — every seeded row is `enabled = true` and stays that way. There is no way today to tell the platform "this model is deprecated, stop offering it, use this other one instead."

Two things make this safe to add without touching dispatch:

- **Selection and dispatch are already decoupled.** `agents.preferred_vendor`/`preferred_model` and `collective_llm_defaults`/`partner_llm_defaults` are free-text columns, not FK'd to `llm_models`. `resolveModelVendor` (`services/gateway/llm_resolve.go`) never checks `enabled`, and `llm_usage` stores raw vendor/model strings. So an entity already pinned to a model that later gets hidden from pickers keeps dispatching exactly as before — retiring is purely a "stop offering this as a fresh pick" feature, never a "stop this from running" feature.
- **The catalogue is platform-global, not per-collective**, by original design (ADR-0119): vendor/model/pricing are facts about the vendor, not something each collective should maintain its own copy of. Retirement is the same kind of fact ("this model's lifecycle has ended, platform-wide") and belongs in the same place, even though the only UI surface for it today is the collective-admin Models tab.

## Decision

**1. Two new nullable columns on `llm_models`, no new table.**

```sql
ALTER TABLE llm_models ADD COLUMN retired_at TIMESTAMPTZ NULL;
ALTER TABLE llm_models ADD COLUMN replacement_model_id UUID NULL REFERENCES llm_models(id) ON DELETE SET NULL;
```

`retired_at` is the reversible soft-state (NULL = active, set = retired; clearing it un-retires). `replacement_model_id` is a self-referential FK to another row in the same table.

**2. `retired_at` and `replacement_model_id` are independent — a replacement may be pre-declared before a model is actually retired, and un-retiring does not clear it.** Three separate single-purpose mutations reflect this: `SetModelRetired`, `SetModelUnretired`, `SetModelReplacement`. An admin can name a successor on a still-active model ahead of time, retire it later in a separate action, change their mind about the successor while the model is retired, and un-retire without losing that pointer. Validated at the gateway HTTP handler layer (mirroring the existing `modelEnabled` pattern for `SetCollectiveLLMDefault`): a replacement must exist, must not itself be retired (no chaining to a dead end), and must not equal the model being edited.

**3. Retirement hides a model from every *selection* mechanism, never from *display*, and never touches dispatch.** `ListLLMModels` gained an options struct (`ListLLMModelsOptions{IncludeRetired bool}`) rather than a second query — zero value (`false`) is today's selector-safe behavior, used unchanged by all 4 picker call sites (admin default, workspace/partner default, agent pin, builder pin). `IncludeRetired: true` is used only by the two admin-catalogue rate-table reads. A model already pinned by an agent, a collective default, or a partner default is left exactly as it was; the raw-text pin displays (agent detail metadata card, builder review step) resolve it via a new `GetLLMModelByVendorModel` lookup (regardless of enabled/retired state) to show a display name and a "Retired — replaced by X" badge, degrading gracefully to the raw string when the pin has no catalogue match (`preferred_model` is free text, not FK'd — a miss is expected, not an error).

**4. Platform-wide action, surfaced on the existing collective-admin Models tab, gated by the existing `integration:manage` permission — no new role.** There is no platform-superadmin concept in this system today, and inventing one for this feature was explicitly ruled out as out of scope.

**5. Retired models move to a separate collapsed "Retired models" `<details>` section**, both on the admin Models tab (with Retire/Un-retire/Set-replacement actions) and the read-only workspace Settings tab (no actions) — not inline in the active rate-card table.

## Consequences

**Positive**
- No dispatch-path change at all — `resolveModelVendor` and `llm_usage` are untouched, so this ships with zero risk to anything currently running.
- Selector and display concerns cleanly separate on one query (`ListLLMModelsOptions`), avoiding a second near-duplicate SQL string.
- Replacement independent of retired state supports the realistic workflow (pre-declare a successor, retire later, or change the successor while retired) without a two-step retire flow.
- Reuses the existing `integration:manage` gate and the agent hide/unhide reversible-toggle UX pattern — no new permission, no new interaction idiom.

**Costs / deferred**
- Nothing auto-migrates an existing pin off a newly-retired model — there is no reconciliation job. Un-retiring simply makes a model selectable again with no side effects; this is by design (dispatch never enforced `enabled`/`retired`), but it does mean a retired model can silently keep accruing spend through old pins indefinitely unless an admin manually re-pins them.
- No CHECK constraint ties `retired_at`/`replacement_model_id` together; validation lives entirely in the Go handler layer, consistent with this repo's existing convention (`modelEnabled`) but meaning a direct DB write could still produce an inconsistent row.
