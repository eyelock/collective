-- +goose Up
-- ADR-0117 — true cost metering: a per-call LLM usage ledger.
--
-- Two tables. `llm_usage` is an append-only LEDGER (the single source of truth
-- for spend; never rebuilt, unlike the usage_aggregates projection). Every LLM
-- call — gateway agent-invoke AND the concierge orchestration loop — appends one
-- immutable row with four token buckets + vendor/model + a snapshot cost.
-- `llm_price_book` is the effective-dated (vendor, model) rate table the cost is
-- computed against. Visibility-only: distribution (ADR-0033) is untouched.

-- The price book — per-million-token rates for each of the four billed buckets,
-- effective-dated so historical rows re-price deterministically (ADR-0117 §3).
-- Platform-global (not tenant-scoped): one rate table for the whole install.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS llm_price_book (
  id                    UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  vendor                TEXT NOT NULL,
  model                 TEXT NOT NULL,
  input_per_mtok        NUMERIC(12,4) NOT NULL DEFAULT 0,  -- regular input
  cache_write_per_mtok  NUMERIC(12,4) NOT NULL DEFAULT 0,  -- 5-min cache write (≈1.25× input)
  cache_read_per_mtok   NUMERIC(12,4) NOT NULL DEFAULT 0,  -- cache read (≈0.1× input)
  output_per_mtok       NUMERIC(12,4) NOT NULL DEFAULT 0,
  currency              TEXT NOT NULL DEFAULT 'USD',
  effective_from        TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (vendor, model, effective_from)
);
-- +goose StatementEnd

-- Seed current Anthropic list prices ($/MTok). Cache rates use Anthropic's
-- documented multipliers: 5-min cache write = 1.25× input, cache read = 0.1×
-- input. effective_from is anchored historically so all prior usage prices to it.
-- +goose StatementBegin
INSERT INTO llm_price_book
  (vendor, model, input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from)
VALUES
  ('anthropic', 'claude-haiku-4-5',  1.00, 1.25, 0.10,  5.00, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
  ('anthropic', 'claude-sonnet-4-6', 3.00, 3.75, 0.30, 15.00, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00'),
  ('anthropic', 'claude-opus-4-8',   5.00, 6.25, 0.50, 25.00, 'USD', TIMESTAMPTZ '2026-01-01 00:00:00+00')
ON CONFLICT (vendor, model, effective_from) DO NOTHING;
-- +goose StatementEnd

-- The ledger. Append-only, immutable. Subject columns (interaction/caller/agent/
-- owner) are SOFT references — no FK — so the billing-audit record survives an
-- interaction compliance-purge (ADR-0057) or an agent/partner deletion, matching
-- the ADR-0090 "usage records … ids only" stance and the usage_aggregates
-- projection. collective_id keeps a real FK (the tenant root is never purged).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS llm_usage (
  id                  UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  outbox_id           UUID NOT NULL UNIQUE,              -- the llm.usage event id; at-least-once drain → ON CONFLICT no-op
  collective_id       UUID NOT NULL REFERENCES collectives(id),
  source              TEXT NOT NULL CHECK (source IN ('gateway','concierge')),
  vendor              TEXT NOT NULL,
  model               TEXT NOT NULL,
  input_tokens        BIGINT NOT NULL DEFAULT 0,
  cache_write_tokens  BIGINT NOT NULL DEFAULT 0,
  cache_read_tokens   BIGINT NOT NULL DEFAULT 0,
  output_tokens       BIGINT NOT NULL DEFAULT 0,
  computed_cost       NUMERIC(14,6) NOT NULL DEFAULT 0,  -- Σ(bucket/1e6 × rate); 0 = no price-book row (flagged in reporting, never fabricated)
  currency            TEXT NOT NULL DEFAULT 'USD',
  priced_at           TIMESTAMPTZ,                       -- the price-book effective_from used; NULL when unpriced
  interaction_id      UUID,                              -- soft ref; gateway calls link, concierge calls NULL
  caller_partner      UUID,                              -- soft ref; the partner who triggered (set even for concierge)
  agent_id            UUID,                              -- soft ref; NULL for concierge discovery
  owner_partner       UUID,                              -- soft ref; NULL for concierge discovery
  occurred_at         TIMESTAMPTZ NOT NULL,
  recorded_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- Reporting access paths: by collective+time (rollups), by vendor/model (cost
-- breakdown), and per-agent (the ADR-0040 analytics surface).
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_llm_usage_collective_occurred ON llm_usage (collective_id, occurred_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_llm_usage_vendor_model ON llm_usage (collective_id, vendor, model);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_llm_usage_agent ON llm_usage (collective_id, agent_id) WHERE agent_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS llm_usage;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS llm_price_book;
-- +goose StatementEnd
