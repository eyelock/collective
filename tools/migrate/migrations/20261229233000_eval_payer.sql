-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0156 §4 — who pays for an eval run a member starts.
--
--   * collective_eval_settings.eval_payer — the collective's setting: 'member'
--     (the default, the member who starts the run) or 'collective'.
--   * skill_evals.payer — the setting as it was when the run started. NULL on a
--     run no member started (scheduled Gold, routing sweeps) and on a run from
--     before this migration. Nothing is backfilled.
--   * llm_usage.payer — the same, on each call's record. The cost split shares
--     a 'collective' record evenly (ADR-0118). NULL on every other record.
------------------------------------------------------------------------------
ALTER TABLE collective_eval_settings
  ADD COLUMN eval_payer TEXT NOT NULL DEFAULT 'member'
    CHECK (eval_payer IN ('member', 'collective'));
ALTER TABLE skill_evals
  ADD COLUMN payer TEXT CHECK (payer IN ('member', 'collective'));
ALTER TABLE llm_usage
  ADD COLUMN payer TEXT CHECK (payer IN ('member', 'collective'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE llm_usage DROP COLUMN IF EXISTS payer;
ALTER TABLE skill_evals DROP COLUMN IF EXISTS payer;
ALTER TABLE collective_eval_settings DROP COLUMN IF EXISTS eval_payer;
-- +goose StatementEnd
