-- +goose Up
-- What an agent eval run's cost is read from (ADR-0156 §4, ADR-0177 §8): the
-- model calls the run recorded in the usage ledger (llm_usage.eval_run_id), and
-- how many got no answer. Both are NULL on a run from before this.
-- partner_runtime: the run's answers came from a Partner's own runtime, so
-- their cost is not known, with or without a ledger row.
ALTER TABLE agent_evals
    ADD COLUMN usage_calls integer,
    ADD COLUMN failed_calls integer,
    ADD COLUMN partner_runtime boolean NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE agent_evals
    DROP COLUMN usage_calls,
    DROP COLUMN failed_calls,
    DROP COLUMN partner_runtime;
