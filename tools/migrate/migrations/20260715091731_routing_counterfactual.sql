-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0159 §6 (issue #505, R4) — the routing-savings honesty constraint:
-- served cost is a metered FACT (llm_usage.computed_cost, unchanged); the
-- projected saving is a LABELLED PROJECTION, reconstructable from recorded
-- fields, never a bare "saving".
--
--   * counterfactual_vendor/model — what the Static ladder WOULD have
--     resolved to for this dispatch, had the skill-routing tier not won
--     (computed in the same resolution pass as the routing decision itself —
--     one extra pure-resolver call with the skill tier absent). NULL on
--     every non-routed row, same convention as routed_skill_id.
--   * counterfactual_output_tokens_est — the ESTIMATED output-token count
--     the counterfactual model would have produced (real answers differ in
--     length across models, so this is never a measurement).
--   * counterfactual_output_estimator — names the estimator that produced
--     that number (e.g. 'skill_historical_mean' or the honest fallback
--     'served_output_proxy') so the projection is reconstructable, not magic.
------------------------------------------------------------------------------
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS counterfactual_vendor TEXT;
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS counterfactual_model TEXT;
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS counterfactual_output_tokens_est BIGINT;
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS counterfactual_output_estimator TEXT;

CREATE INDEX IF NOT EXISTS idx_llm_usage_counterfactual ON llm_usage (collective_id, routed_skill_id)
  WHERE counterfactual_vendor IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_llm_usage_counterfactual;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS counterfactual_output_estimator;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS counterfactual_output_tokens_est;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS counterfactual_model;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS counterfactual_vendor;
-- +goose StatementEnd
