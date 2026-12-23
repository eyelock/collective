-- +goose Up
-- RAG wave 1 (collective #991) — embedding models in the catalogue.
-- llm_models gains a capability ('chat' | 'embeddings') and, for embedding
-- models, the vector width (dimensions). Existing rows are all chat models.
-- IDs/prices taken from OpenAI's live pricing page (never recall):
--   https://platform.openai.com/docs/pricing, 2026-12-13
--   text-embedding-3-small $0.02 / MTok, text-embedding-3-large $0.13 / MTok
--   (input only: embeddings have no output, cache-read or cache-write bucket).
--   Widths: 1536 and 3072 (OpenAI's documented default output sizes).

-- +goose StatementBegin
ALTER TABLE llm_models
  ADD COLUMN IF NOT EXISTS capability TEXT NOT NULL DEFAULT 'chat'
    CHECK (capability IN ('chat', 'embeddings')),
  ADD COLUMN IF NOT EXISTS dimensions INTEGER NOT NULL DEFAULT 0
    CHECK (dimensions >= 0);
-- +goose StatementEnd

-- An embedding model has a width; a chat model has none.
-- +goose StatementBegin
ALTER TABLE llm_models
  ADD CONSTRAINT llm_models_dimensions_match_capability
  CHECK ((capability = 'embeddings') = (dimensions > 0));
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO llm_models (vendor, model, display_name, enabled, supports_tools, context_window, capability, dimensions)
VALUES
  ('openai', 'text-embedding-3-small', 'OpenAI text-embedding-3-small', true, false, 8191, 'embeddings', 1536),
  ('openai', 'text-embedding-3-large', 'OpenAI text-embedding-3-large', true, false, 8191, 'embeddings', 3072)
ON CONFLICT (vendor, model) DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO llm_price_book
  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
VALUES
  ('openai', 'text-embedding-3-small', 0.02, 0, 0, 0, 'USD', '2026-12-13T00:00:00Z'),
  ('openai', 'text-embedding-3-large', 0.13, 0, 0, 0, 'USD', '2026-12-13T00:00:00Z')
ON CONFLICT (vendor, model, effective_from) DO NOTHING;
-- +goose StatementEnd

-- The registry of which embedding model each dense index was built with.
-- The per-store index work (collective #993) registers a row here when it
-- builds an index; retiring a model that has a row is refused (a retired
-- model could no longer embed queries against its own index).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS embedding_index_models (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  llm_model_id  UUID NOT NULL REFERENCES llm_models(id),
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_embedding_index_models_model ON embedding_index_models (llm_model_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS embedding_index_models;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM llm_price_book
 WHERE vendor = 'openai' AND model IN ('text-embedding-3-small', 'text-embedding-3-large')
   AND effective_from = '2026-12-13T00:00:00Z';
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM llm_models WHERE vendor = 'openai' AND model IN ('text-embedding-3-small', 'text-embedding-3-large');
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE llm_models DROP CONSTRAINT IF EXISTS llm_models_dimensions_match_capability;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE llm_models DROP COLUMN IF EXISTS dimensions, DROP COLUMN IF EXISTS capability;
-- +goose StatementEnd
