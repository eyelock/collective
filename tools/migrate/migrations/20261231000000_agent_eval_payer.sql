-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0177 §8 — who pays for a test run of an agent, as the collective's
-- setting was when the run started (ADR-0156 §4). NULL on a run from before
-- this migration. Nothing is backfilled.
------------------------------------------------------------------------------
ALTER TABLE agent_evals
  ADD COLUMN payer TEXT CHECK (payer IN ('member', 'collective'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_evals DROP COLUMN IF EXISTS payer;
-- +goose StatementEnd
