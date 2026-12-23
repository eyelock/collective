# ADR-0151 — Platform-wide default model, sourced from the catalogue

**Status:** Accepted
**Implementation:** Done — migration, gateway store/resolvers/handlers, web handler/template, tests.
**Date:** 2026-07-02
**Builds on:** ADR-0119 (multi-vendor catalogue + resolution chain), ADR-0149 (retire-llm-model — the enabled/retired distinction this reuses), ADR-0150 (platform model admin — the role that gates writing this)

---

## Context

Before this ADR, the bottom tier of axis 1 in `resolveModelVendor` (ADR-0119
§3 — *which* vendor/model an agent or the concierge runs) was a single Go
process's `ANTHROPIC_MODEL` env var, read once at gateway startup
(`services/gateway/main.go`) into the `LLMClient.Vendor`/`.Model` fields and
exposed via `s.llm.platformVendor()`/`s.llm.Model`. There was no UI, no
per-environment override without a redeploy, and no connection at all to the
`llm_models` catalogue table that every other tier (collective default,
partner default, agent pin) already selects from.

The ask: let the platform-wide default be set from the same catalogue, via
the UI a platform model admin (ADR-0150) already has, while keeping the env
var as a genuine floor — the value used only when the catalogue has no row
flagged as the default. This is not a new capability tier in the trust sense
(it slots in exactly where the env var used to sit); it's moving *where the
value comes from* from a deploy-time config to a live, catalogue-backed
setting.

**Column vs. new table.** The first implementation attempt was a dedicated
singleton table (`platform_llm_default`, a fixed-UUID primary-key row,
mirroring the upsert shape `collective_llm_defaults`/`partner_llm_defaults`
already use). That shape is right for those two tables because a collective
or partner's default is a free-text `(vendor, model)` pair that may point at
a model outside the catalogue's current enabled set (e.g. a soon-to-be-added
model) — decoupling was already the design. The platform default has no such
need: it must always be one specific, currently-enabled catalogue row, so a
boolean flag directly on that row is a real, FK-equivalent pointer rather
than a duplicated free-text pair that could drift out of sync with the
catalogue. Rebuilt as a column for that reason.

## Decision

**1. `llm_models.is_platform_default BOOLEAN NOT NULL DEFAULT false` + a
partial unique index, not a new table.**

```sql
ALTER TABLE llm_models
  ADD COLUMN is_platform_default BOOLEAN NOT NULL DEFAULT false;

CREATE UNIQUE INDEX idx_llm_models_one_platform_default
  ON llm_models (is_platform_default) WHERE is_platform_default;
```

The partial unique index enforces "at most one flagged row" at the database
level — the same mechanism Postgres would use for any other singleton
invariant. `SetPlatformLLMDefault` clears the previous flag and sets the new
one inside a single transaction, so the index never sees two `true` rows even
transiently.

**2. Inserted as a new tier between the collective default and the env-var
floor**, not replacing the env var. The full axis-1 chain is now: agent pin →
partner default (agent owner's) → collective default → **platform DB default
(this column)** → env-var floor (`ANTHROPIC_MODEL` / `defaultModel`
constant). A new `(*server).platformFloor(ctx)` helper in
`services/gateway/llm_resolve.go` owns the DB-lookup-with-env-fallback logic
once; both `resolveLLM` (per-invocation dispatch) and `handleLLMConfig` (the
concierge's discovery-turn resolver) call it instead of reading
`s.llm.platformVendor()`/`s.llm.Model` directly. A store lookup failure logs
and falls back to the env var, exactly like every other tier's "hiccup
degrades, never blocks dispatch" pattern (ADR-0119 §6).

**3. Never contributes to `pinned`.** `resolveModelVendor`'s `pinned` output
means "a tier above the platform floor deliberately chose a vendor," which
governs whether a missing key fails honest vs. degrades to the canned dev
reply. The platform DB default is semantically still *the floor* — an
operator-wide fallback, not a deliberate per-collective/per-agent choice — so
it's passed into `resolveModelVendor` as the `platVendor`/`platModel`
arguments, the same argument position the env var previously occupied, and
never sets `pinned`. This matches the existing (undocumented until now)
behavior that the env-var floor never set `pinned` either.

**4. Read is open to any authenticated member; write is gated by platform
model admin (ADR-0150), not `integration:manage`.** `GET
/v1/llm/platform-default` mirrors the collective/partner default read
endpoints (low-sensitivity, any member). `PUT /v1/llm/platform-default`
reuses `requirePlatformModelAdmin` — the same role that gates catalogue
mutation (retire/replace/add) — rather than the per-collective
`integration:manage` permission, because this is a platform-wide setting,
not a collective-scoped one. A non-empty `(vendor, model)` must be in the
enabled catalogue (`modelEnabled`, the same check the collective/partner
default writes already use); empty clears the flag and falls back to the env
var.

**5. UI: a "Platform default" card on the admin Models tab**, positioned
above the existing "Collective default" card. A platform model admin sees an
editable `model_picker` form; anyone else sees the current value (or "none
set — using the gateway floor") read-only, with a note about the required
role — following the same read/write asymmetry ADR-0150 established for the
rest of this tab.

## Consequences

**Positive**
- Closes the last un-UI'd config knob in the axis-1 resolution chain — every
  tier now traces to either a live DB value or, at the very bottom, one
  documented env var.
- The partial unique index makes "at most one platform default" a database
  guarantee, not an application convention that a second concurrent writer
  could violate.
- No new trust boundary: write is gated by the same role that already
  manages the catalogue those defaults must come from.

**Costs / deferred**
- The env var (`ANTHROPIC_MODEL`) is not removed. It remains the genuine
  floor for a fresh environment with an empty catalogue-default flag (e.g.
  a brand-new dev box before any migration seeds a model), and as a
  deploy-time override that doesn't require a platform model admin to exist
  yet. Removing it entirely is out of scope here.
