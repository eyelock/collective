-- +goose Up
-- ADR-0119 — make the multi-vendor catalogue actually multi-vendor: seed the
-- OpenAI frontier line alongside the Anthropic trio. Models + prices land
-- together because a model is only offerable once it has a price-book row
-- (ADR-0119 §2) — splitting them would open a window of unpriced models.
--
-- IDs/prices/context windows taken from OpenAI's live API docs (never recall):
--   developers.openai.com/api/docs/pricing + per-model pages, 2026-06-23.

-- The selectable models. supports_tools=true: all four confirm function
-- calling in Chat Completions (the gateway/concierge adapters use it).
-- +goose StatementBegin
INSERT INTO llm_models (vendor, model, display_name, enabled, supports_tools, context_window)
VALUES
  ('openai', 'gpt-5.4-nano', 'GPT-5.4 nano', true, true,  400000),
  ('openai', 'gpt-5.4-mini', 'GPT-5.4 mini', true, true,  400000),
  ('openai', 'gpt-5.4',      'GPT-5.4',      true, true, 1050000),
  ('openai', 'gpt-5.5',      'GPT-5.5',      true, true, 1050000)
ON CONFLICT (vendor, model) DO NOTHING;
-- +goose StatementEnd

-- OpenAI list prices ($/MTok). OpenAI's cache model differs from Anthropic's:
-- there is NO cache-write surcharge (caching is automatic) and a cache hit
-- bills input at a 90%-off rate. So cache_write = input (the honest cost if a
-- token ever lands in that bucket) and cache_read = the cached-input rate
-- (0.1× input). effective_from matches the Anthropic seed's anchor so any
-- usage prices deterministically against it.
-- +goose StatementBegin
INSERT INTO llm_price_book
  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
VALUES
  ('openai', 'gpt-5.4-nano', 0.20, 0.20, 0.02,  1.25, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
  ('openai', 'gpt-5.4-mini', 0.75, 0.75, 0.075, 4.50, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
  ('openai', 'gpt-5.4',      2.50, 2.50, 0.25, 15.00, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
  ('openai', 'gpt-5.5',      5.00, 5.00, 0.50, 30.00, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00')
ON CONFLICT (vendor, model, effective_from) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM llm_price_book WHERE vendor = 'openai'
  AND model IN ('gpt-5.4-nano','gpt-5.4-mini','gpt-5.4','gpt-5.5')
  AND effective_from = TIMESTAMPTZ '2026-01-01 00:00:00+00';
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM llm_models WHERE vendor = 'openai'
  AND model IN ('gpt-5.4-nano','gpt-5.4-mini','gpt-5.4','gpt-5.5');
-- +goose StatementEnd
