-- +goose Up
-- ADR-0118 — true-cost distribution supersedes the interaction-count proxy.
--
-- Distribution stops counting interactions and starts summing real money
-- (Σ computed_cost over the ADR-0117 llm_usage ledger). Two schema consequences
-- on the single policy row:
--
--   * unit_cost retires — the proxy multiplier (interaction_count × unit_cost)
--     has no meaning once cost is a true ledger sum.
--   * every key_source (ADR-0119) becomes a billable bucket with its own
--     markup, NOT a hard exclusion. Each row's bill = computed_cost × the
--     multiplier for that row's key_source. A "tax" later is a value change,
--     never a model change:
--       - markup_multiplier      (platform key, default 1.0) — the recoverable
--                                 bucket; >1.0 recovers ops overhead.
--       - collective_key_markup  (collective shared key, default 0.0) — the
--                                 collective paid the vendor out-of-band; bills
--                                 0 today.
--       - partner_key_markup     (partner BYOK, default 0.0) — the partner
--                                 prepaid the vendor; bills 0 today (no
--                                 double-charge). True cost is still surfaced as
--                                 an estimate regardless of the multiplier.
--   * concierge_cost_allocation — concierge-discovery rows carry NULL
--     owner_partner but keep caller_partner (ADR-0117 §5); this dial decides
--     whether that collective-borne pool splits evenly or attributes to the
--     triggering caller. Separate from `method`, which splits agent-owned cost.

-- +goose StatementBegin
ALTER TABLE cost_distribution_policy
  DROP COLUMN IF EXISTS unit_cost,
  ADD COLUMN IF NOT EXISTS markup_multiplier     NUMERIC NOT NULL DEFAULT 1.0,
  ADD COLUMN IF NOT EXISTS collective_key_markup NUMERIC NOT NULL DEFAULT 0.0,
  ADD COLUMN IF NOT EXISTS partner_key_markup    NUMERIC NOT NULL DEFAULT 0.0,
  ADD COLUMN IF NOT EXISTS concierge_cost_allocation TEXT NOT NULL DEFAULT 'even'
    CHECK (concierge_cost_allocation IN ('even','per_caller'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE cost_distribution_policy
  DROP COLUMN IF EXISTS markup_multiplier,
  DROP COLUMN IF EXISTS collective_key_markup,
  DROP COLUMN IF EXISTS partner_key_markup,
  DROP COLUMN IF EXISTS concierge_cost_allocation,
  ADD COLUMN IF NOT EXISTS unit_cost NUMERIC(12,4) NOT NULL DEFAULT 0;
-- +goose StatementEnd
