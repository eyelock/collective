-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0140 — Silver grade: on-demand eval loop with LLM-judge scorecard.
--
-- Three additions on top of the Bronze schema (ADR-0156):
--   * skills.evals_json        — the author's eval cases (agentskills.io shape),
--                                unencrypted JSONB. NULL = no evals (Silver locked).
--   * skill_evals.benchmark    — the agentskills.io benchmark.json run summary
--                                (with/without/delta pass-rate + tokens + time).
--   * skill_evals.applied_threshold — the Silver pass-rate threshold RESOLVED at
--                                submission time, stored so the grade decision is
--                                auditable even if collective/partner settings change.
--   * skill_eval_cases         — one row per eval case per run (per-case scorecard).
------------------------------------------------------------------------------

-- Eval cases authored for the skill. Unencrypted (test prompts are not business
-- data) so the scorecard and suggest-evals can read them without the workspace
-- key. NULL = the skill has no evals yet; Silver is not unlocked.
ALTER TABLE skills ADD COLUMN IF NOT EXISTS evals_json JSONB;

-- The aggregate run summary (agentskills.io benchmark.json shape). Default '{}'
-- so a freshly-queued row reads cleanly before the worker fills it in.
ALTER TABLE skill_evals ADD COLUMN IF NOT EXISTS benchmark JSONB NOT NULL DEFAULT '{}';

-- The pass-rate threshold applied to THIS run (resolved from collective + partner
-- settings at submission). 0 for Bronze rows (no threshold concept).
ALTER TABLE skill_evals ADD COLUMN IF NOT EXISTS applied_threshold DOUBLE PRECISION NOT NULL DEFAULT 0;

-- 'queued' and 'running' are added to the status domain: a Silver run is a job
-- (ADR-0140 §5), so its row exists in a pre-terminal state while the worker runs.
ALTER TABLE skill_evals DROP CONSTRAINT IF EXISTS skill_evals_status_check;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_status_check
  CHECK (status IN ('queued', 'running', 'passed', 'failed', 'error'));

-- One row per eval case per run. The per-case scorecard the Silver panel renders.
CREATE TABLE IF NOT EXISTS skill_eval_cases (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  eval_id           UUID        NOT NULL REFERENCES skill_evals(id) ON DELETE CASCADE,
  -- matches the integer id of the case in skills.evals_json.
  case_id           INTEGER     NOT NULL,
  prompt            TEXT        NOT NULL DEFAULT '',
  with_output       TEXT        NOT NULL DEFAULT '',
  without_output    TEXT        NOT NULL DEFAULT '',
  -- agentskills.io grading.json shape: {assertion_results, check_results, summary}.
  results           JSONB       NOT NULL DEFAULT '{}',
  with_passes       INTEGER     NOT NULL DEFAULT 0,
  without_passes    INTEGER     NOT NULL DEFAULT 0,
  total             INTEGER     NOT NULL DEFAULT 0,
  skipped           BOOLEAN     NOT NULL DEFAULT false,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_skill_eval_cases_eval ON skill_eval_cases (eval_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_eval_cases;
ALTER TABLE skill_evals DROP CONSTRAINT IF EXISTS skill_evals_status_check;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_status_check
  CHECK (status IN ('passed', 'failed', 'error'));
ALTER TABLE skill_evals DROP COLUMN IF EXISTS applied_threshold;
ALTER TABLE skill_evals DROP COLUMN IF EXISTS benchmark;
ALTER TABLE skills DROP COLUMN IF EXISTS evals_json;
-- +goose StatementEnd
