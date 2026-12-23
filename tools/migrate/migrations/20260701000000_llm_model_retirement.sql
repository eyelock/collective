-- +goose Up
-- ADR-0149 — retire/un-retire a catalogue model, with an independent
-- replacement pointer (reversible soft-state, platform-wide).
--
-- Retirement only hides a model from future selection (picker option lists);
-- it does NOT block dispatch for entities already pinned to it — llm_usage
-- and agents.preferred_vendor/preferred_model store raw strings, decoupled
-- from llm_models (ADR-0119 §2/§7), so an existing pin keeps working.
--
-- replacement_model_id is independent of retired_at: an admin may pre-declare
-- a successor on a still-active model, and un-retiring does not clear it.

-- +goose StatementBegin
ALTER TABLE llm_models
  ADD COLUMN IF NOT EXISTS retired_at TIMESTAMPTZ NULL;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE llm_models
  ADD COLUMN IF NOT EXISTS replacement_model_id UUID NULL
    REFERENCES llm_models(id) ON DELETE SET NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE llm_models DROP COLUMN IF EXISTS replacement_model_id;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE llm_models DROP COLUMN IF EXISTS retired_at;
-- +goose StatementEnd
