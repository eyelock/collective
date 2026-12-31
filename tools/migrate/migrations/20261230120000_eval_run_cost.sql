-- The actual cost of an eval run (ADR-0156 §4). Each usage record of a run
-- names it; the run records how many calls it made, so a cost read before the
-- ledger has them all says it is pending. Runs from before this have neither,
-- and their cost is not recorded.

-- +goose Up
ALTER TABLE llm_usage ADD COLUMN eval_run_id uuid;
CREATE INDEX llm_usage_eval_run_idx ON llm_usage (eval_run_id) WHERE eval_run_id IS NOT NULL;

ALTER TABLE skill_evals
    ADD COLUMN usage_calls integer,
    ADD COLUMN failed_calls integer;

-- +goose Down
ALTER TABLE skill_evals
    DROP COLUMN usage_calls,
    DROP COLUMN failed_calls;
DROP INDEX llm_usage_eval_run_idx;
ALTER TABLE llm_usage DROP COLUMN eval_run_id;
