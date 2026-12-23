-- +goose Up
-- ADR-0119 — LLM provider adapter, multi-vendor selection, and partner BYOK.
--
-- Four additions, all about WHICH (vendor, model) runs and WHOSE key pays:
--   * llm_models           — the selectable (vendor, model) catalogue + capability
--                            flags; pricing stays in llm_price_book (ADR-0117).
--   * agents.preferred_vendor — typed beside the existing preferred_model (FR66);
--                            empty = inherit. Applies to collective-owned agents.
--   * collective_llm_defaults — the per-collective default (vendor, model), the
--                            middle tier of the resolution chain.
--   * llm_usage.key_source — which key paid the vendor (platform|collective|
--                            partner); the per-row signal ADR-0118 §4 waits on.
-- BYOK credentials themselves reuse the encrypted `integrations` table
-- (ADR-0086/0097) — a new adapter_type family, no new table here.

-- The selectable catalogue. Platform-global (not tenant-scoped). A model is
-- only offerable when enabled AND it has a price-book row (else cost can't be
-- metered — ADR-0119 §2).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS llm_models (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  vendor          TEXT NOT NULL,
  model           TEXT NOT NULL,
  display_name    TEXT NOT NULL,
  enabled         BOOLEAN NOT NULL DEFAULT true,
  supports_tools  BOOLEAN NOT NULL DEFAULT true,
  context_window  INTEGER NOT NULL DEFAULT 0,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (vendor, model)
);
-- +goose StatementEnd

-- Seed the Anthropic models in use (the first adapter). New vendors add rows
-- here + an adapter impl + price-book rows (ADR-0119 consequences).
-- +goose StatementBegin
INSERT INTO llm_models (vendor, model, display_name, enabled, supports_tools, context_window)
VALUES
  ('anthropic', 'claude-haiku-4-5',  'Claude Haiku 4.5',  true, true,  200000),
  ('anthropic', 'claude-sonnet-4-6', 'Claude Sonnet 4.6', true, true, 1000000),
  ('anthropic', 'claude-opus-4-8',   'Claude Opus 4.8',   true, true, 1000000)
ON CONFLICT (vendor, model) DO NOTHING;
-- +goose StatementEnd

-- Per-agent vendor, typed beside the existing preferred_model (FR66). Empty =
-- inherit the collective/platform default. Applies to owner_scope='collective'.
-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN IF NOT EXISTS preferred_vendor TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- The per-collective default (vendor, model) — one row per collective, the
-- cost_distribution_policy precedent. Empty = fall through to the platform env.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS collective_llm_defaults (
  collective_id   UUID PRIMARY KEY REFERENCES collectives(id),
  default_vendor  TEXT NOT NULL DEFAULT '',
  default_model   TEXT NOT NULL DEFAULT '',
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_by      UUID REFERENCES partners(id)
);
-- +goose StatementEnd

-- Which key paid the vendor (ADR-0118 §4). Existing rows are platform-key by
-- definition (the pre-BYOK no-op state), so default 'platform'.
-- +goose StatementBegin
ALTER TABLE llm_usage
  ADD COLUMN IF NOT EXISTS key_source TEXT NOT NULL DEFAULT 'platform'
  CHECK (key_source IN ('platform','collective','partner'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE llm_usage DROP COLUMN IF EXISTS key_source;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS collective_llm_defaults;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN IF EXISTS preferred_vendor;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS llm_models;
-- +goose StatementEnd
