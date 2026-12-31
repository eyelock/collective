-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0177 §4 — a test of an agent is tagged, so it never counts as live use.
-- §7 — why a run ended in 'error'.
------------------------------------------------------------------------------
ALTER TABLE interactions ADD COLUMN IF NOT EXISTS is_test BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE agent_evals ADD COLUMN IF NOT EXISTS reason TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_evals DROP COLUMN IF EXISTS reason;
ALTER TABLE interactions DROP COLUMN IF EXISTS is_test;
-- +goose StatementEnd
