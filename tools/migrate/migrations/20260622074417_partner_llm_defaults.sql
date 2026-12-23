-- +goose Up
-- ADR-0119 — the per-partner default (vendor, model): a Partner's own default
-- for the agents they own, slotting into the what-runs chain between the agent
-- pin and the collective default (agent pin -> partner -> collective -> platform).
-- One row per partner; empty = inherit the collective default. The who-pays axis
-- is unaffected (that follows the caller's BYOK key, ADR-0119 §3).
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS partner_llm_defaults (
  partner_id      UUID PRIMARY KEY REFERENCES partners(id),
  default_vendor  TEXT NOT NULL DEFAULT '',
  default_model   TEXT NOT NULL DEFAULT '',
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS partner_llm_defaults;
-- +goose StatementEnd
