-- +goose Up
-- ADR-0151 — a platform-wide default model, settable by a platform model
-- admin (ADR-0150) instead of only via the gateway's ANTHROPIC_MODEL env var.
-- Inserted as a new tier between the collective default and the env-var
-- floor in resolveModelVendor's chain (agent pin → partner default →
-- collective default → PLATFORM DEFAULT (this column) → env-var floor). The
-- env var stays as the ultimate fallback — used only when no row here is
-- flagged.
--
-- A column on llm_models rather than a separate table: the default is always
-- one specific catalogue row, so a boolean flag on that row is a real FK-
-- backed pointer, not a free-text (vendor, model) pair duplicated elsewhere
-- (the shape collective_llm_defaults/partner_llm_defaults use, but those
-- predate the catalogue existing as a real join target). The partial unique
-- index enforces "at most one" the same way Postgres enforces any other
-- singleton invariant — no app-level race between clearing the old default
-- and setting the new one within a single transaction.
-- +goose StatementBegin
ALTER TABLE llm_models
  ADD COLUMN IF NOT EXISTS is_platform_default BOOLEAN NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS idx_llm_models_one_platform_default
  ON llm_models (is_platform_default) WHERE is_platform_default;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_llm_models_one_platform_default;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE llm_models DROP COLUMN IF EXISTS is_platform_default;
-- +goose StatementEnd
