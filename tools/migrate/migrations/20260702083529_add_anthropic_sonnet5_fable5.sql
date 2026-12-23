-- +goose Up
-- ADR-0119 — add Anthropic's Claude 5 family: Sonnet 5 and Fable 5.
-- IDs/prices/context window taken from Anthropic's live docs (never recall):
--   https://platform.claude.com/docs/en/about-claude/pricing, 2026-07-02.
--
-- Claude Mythos 5 (also on that page) is explicitly "limited availability" —
-- not general-availability, so it is deliberately NOT seeded here.

-- +goose StatementBegin
INSERT INTO llm_models (vendor, model, display_name, enabled, supports_tools, context_window)
VALUES
  ('anthropic', 'claude-sonnet-5', 'Claude Sonnet 5', true, true, 1000000),
  ('anthropic', 'claude-fable-5',  'Claude Fable 5',  true, true, 1000000)
ON CONFLICT (vendor, model) DO NOTHING;
-- +goose StatementEnd

-- Claude Sonnet 5 ships with time-boxed introductory pricing: $2/$10 per MTok
-- in/out through 2026-08-31, then $3/$15 (identical to Sonnet 4.6) from
-- 2026-09-01. Both effective-dated rows are seeded now, anchored to static
-- literals (not now()) so this migration's Down stays exact regardless of
-- when it runs — matching every other price-book seed in this repo. The
-- transition then happens automatically (ListLLMModels/the ledger pick the
-- latest effective_from <= now() row), no follow-up migration required — the
-- 2026-09-01 date is Anthropic's own documented cutover, not a guess. Cache
-- multipliers per Anthropic's documented 1.25x (5m write) / 0.1x (read) of
-- base input, for each rate.
-- +goose StatementBegin
INSERT INTO llm_price_book
  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
VALUES
  ('anthropic', 'claude-sonnet-5', 2.00, 2.50, 0.20, 10.00, 'USD', TIMESTAMPTZ '2026-07-02 00:00:00+00'),
  ('anthropic', 'claude-sonnet-5', 3.00, 3.75, 0.30, 15.00, 'USD', TIMESTAMPTZ '2026-09-01 00:00:00+00'),
  ('anthropic', 'claude-fable-5', 10.00, 12.50, 1.00, 50.00, 'USD', TIMESTAMPTZ '2026-07-02 00:00:00+00')
ON CONFLICT (vendor, model, effective_from) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM llm_price_book WHERE vendor = 'anthropic'
  AND model IN ('claude-sonnet-5','claude-fable-5')
  AND effective_from IN (TIMESTAMPTZ '2026-07-02 00:00:00+00', TIMESTAMPTZ '2026-09-01 00:00:00+00');
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM llm_models WHERE vendor = 'anthropic'
  AND model IN ('claude-sonnet-5','claude-fable-5');
-- +goose StatementEnd
