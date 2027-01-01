-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0177 §1 — a copy of what a test run of an agent tests: its prompt, the
-- model asked to answer and the cases. NULL on a run from before this
-- migration, which says it is not known what was tested. Nothing is
-- backfilled. It goes with the run, and so with the agent.
------------------------------------------------------------------------------
ALTER TABLE agent_evals ADD COLUMN tested JSONB;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_evals DROP COLUMN IF EXISTS tested;
-- +goose StatementEnd
