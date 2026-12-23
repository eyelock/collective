---
name: collective-llm-models
description: Add a new LLM model, update its rates, or retire a superseded model in the catalogue (llm_models / llm_price_book, ADR-0117/0119/0149/0150). Load this whenever asked to add a vendor's new model, refresh pricing, or deprecate an old one — the model id must exactly match what the vendor's API expects, and getting the shape wrong either silently breaks dispatch or corrupts historical cost accuracy.
---

# Adding / updating / retiring LLM catalogue models

Three distinct operations, three distinct mechanisms. Pick the right one — they are not interchangeable.

| Ask | Mechanism |
|---|---|
| "Anthropic released Claude X" / "add GPT-Y" (one model, right now) | **Live admin action** — the "Add a model" form at `/admin#models` (ADR-0150) |
| "seed several new models at once" / scripted bulk add | **Migration** — INSERT into `llm_models` + `llm_price_book` |
| "the price for model X changed" | **Migration** — INSERT a new dated `llm_price_book` row, never UPDATE |
| "model X is deprecated, use Y instead" | **Live admin action** at `/admin#models` (ADR-0149) — Retire + optional replacement, not a migration |

All three admin-tab actions (add, retire, replace) are gated by the **platform model-admin** role (ADR-0150) — a platform-wide grant, not a collective one. If you're not one, ask an existing platform model admin to grant it to you from the same tab (or, for the very first one ever on a fresh install, run `provision-partner platform-admin` — ADR-0150 decision 3; no migration grants it).

## The one fact that breaks everything if wrong

The `model` column value is sent **verbatim, unmapped** in the vendor API request body — see `services/gateway/openai.go`'s `req.Model` / `services/gateway/provider.go`'s dispatch path. There is no translation layer between the catalogue string and what hits the vendor's endpoint. If the string in `llm_models.model` doesn't exactly match the vendor's own model id (case, hyphens, version suffix — all of it), every call to that model fails at the vendor, not in this codebase, and nothing here will catch it before then.

**Before adding a model: pull the exact model id from the vendor's own current docs** (Anthropic's model list / OpenAI's pricing page), not from memory, not from a guess extrapolated off the existing naming pattern. If you're the one filling in the "Add a model" form, put the source + date in your own notes/PR description; if you're writing a migration, cite it in the migration comment (see precedent below) — either way this is a project convention, not optional.

## Adding a new model — one at a time: the UI

Go to `/admin#models` as a platform model admin and use the **"Add a model"** form (vendor, model id, display name, context window, supports-tools checkbox, and the four per-MTok rates). It creates the `llm_models` row and its `llm_price_book` rate together in one transaction — a model can't land unpriced-and-broken through this path, and it refuses outright (409) if that `(vendor, model)` already exists, so it can't accidentally reprice something live. This is the default path now; reach for a migration only when seeding several models at once or scripting a bulk import.

## Adding a new model — bulk/scripted: the migration

One migration, catalogue row + price row **together** — never split across two migrations. A model with no price-book row is `Priced=false` and `ListLLMModels` treats it as unselectable (ADR-0119 §2: "enabled AND priced"), so if you land the catalogue row first, it's landed-but-broken until the follow-up price migration merges.

```
make migrate-create NAME=add_<vendor>_<model_slug>
```

Follow this shape exactly — it's the actual precedent (`tools/migrate/migrations/20260622232846_seed_openai_models_and_prices.sql`), not a hypothetical:

```sql
-- +goose Up
-- ADR-0119 — add <Vendor>'s <Model Name>.
-- IDs/prices/context window taken from <vendor>'s live docs (never recall):
--   <exact URL>, <today's date>.

-- +goose StatementBegin
INSERT INTO llm_models (vendor, model, display_name, enabled, supports_tools, context_window)
VALUES
  ('<vendor>', '<exact-vendor-model-id>', '<Human Display Name>', true, <true|false>, <context_window_int>)
ON CONFLICT (vendor, model) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO llm_price_book
  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
VALUES
  ('<vendor>', '<exact-vendor-model-id>', <input>, <cache_write>, <cache_read>, <output>, 'USD', now())
ON CONFLICT (vendor, model, effective_from) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM llm_price_book WHERE vendor = '<vendor>' AND model = '<exact-vendor-model-id>' AND effective_from = <same literal as Up, or a subquery matching it>;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM llm_models WHERE vendor = '<vendor>' AND model = '<exact-vendor-model-id>';
-- +goose StatementEnd
```

Notes that trip people up:
- `supports_tools` — confirm the model actually supports function calling in the API mode this codebase uses (Chat Completions for OpenAI, Messages for Anthropic); don't assume every model in a family does.
- **Cache pricing differs by vendor, don't cross-apply one vendor's multiplier to another.** Anthropic: `cache_write_per_mtok ≈ 1.25× input` (5-min cache write surcharge), `cache_read_per_mtok ≈ 0.1× input`. OpenAI: no cache-write surcharge at all (caching is automatic) — set `cache_write_per_mtok = input_per_mtok` (the honest cost if a token ever lands there), `cache_read_per_mtok` = OpenAI's documented cached-input rate (typically ≈0.1× input, but check — it moves). See the OpenAI seed migration's comment for the reasoning if unsure.
- `effective_from` — use `now()` for a model landing today; only backdate (like the two existing seeds anchor to `2026-01-01`) if you're deliberately re-seeding historical rows to price past usage. Don't backdate a genuinely-new model — there's no usage before it existed.
- Both `ON CONFLICT ... DO NOTHING` clauses are load-bearing — without them, re-running migrate (CI, a fresh dev box) fails on the second apply.
- `ON CONFLICT (vendor, model, effective_from) DO NOTHING` means the Down's `DELETE ... AND effective_from = ...` must match the literal (or subquery) used in Up, otherwise Down deletes nothing or deletes the wrong row on a table with more than one price generation for that model.

## Updating pricing on an existing model

**Never `UPDATE` a `llm_price_book` row.** Historical `llm_usage` rows carry a `priced_at` snapshot of which effective-dated rate they billed against (ADR-0117 §3) — mutating a price row in place silently re-prices history that already happened. Insert a new row instead:

```sql
-- +goose Up
-- ADR-0117 — <vendor> revised <model> pricing effective <date>, per <URL>.
-- +goose StatementBegin
INSERT INTO llm_price_book
  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
VALUES
  ('<vendor>', '<model>', <new_input>, <new_cache_write>, <new_cache_read>, <new_output>, 'USD', now())
ON CONFLICT (vendor, model, effective_from) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM llm_price_book WHERE vendor = '<vendor>' AND model = '<model>' AND effective_from = <same literal as Up>;
-- +goose StatementEnd
```

`ListLLMModels` and the ledger's cost computation both pick the latest `effective_from <= now()` row automatically — no code change needed, the new rate takes effect the moment the migration lands.

## Retiring a superseded model

This is a **live toggle**, not a migration — ADR-0149 shipped exactly this workflow: go to `/admin#models`, optionally use "Save replacement" on the old model's row to point at its successor, then click "Retire". This hides it from every picker immediately, doesn't touch anything already pinned to it (dispatch never enforced `enabled`/`retired`), and is reversible via "Un-retire" in the collapsed "Retired models" section. Only reach for a migration-driven retire if you're scripting a bulk operation across many models at once — direct `UPDATE llm_models SET retired_at = now(), replacement_model_id = ...` works fine but skip it for the single-model case; the UI is simpler and self-documenting in the audit sense (whoever clicked it is the actor, not "a migration ran").

## Verification before calling it done

**Via the UI (single model add, or retire/replace):** open `/admin#models` as a platform model admin, confirm the model appears in the rate-card table (or, for a retire, moves into the collapsed "Retired models" section) with the values you expect. If it's a genuinely new vendor (not just a new model on an existing one), also confirm `services/gateway`'s adapter for that vendor actually exists and is wired into dispatch (`provider.go`) — adding a catalogue row for a vendor with no adapter creates a selectable-but-broken model.

**Via a migration (bulk add or a price update):**
1. `make migrate-status` — confirm the new migration is `Pending`, not silently skipped (wrong filename timestamp, or it collided with an already-applied one).
2. `make dev-infra` (or `make dev-detached`) to apply it against the local dev DB.
3. Open `/admin#models` — confirm the new/updated model appears in the rate-card table with the rates you expect, and (for a price update) that the *old* rate is gone from the live table but the model itself is unaffected.
4. Same adapter-existence check as above for a genuinely new vendor.
