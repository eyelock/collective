-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0146 — Gold grade: continuous regression + drift alerting.
--
-- Four additions:
--   * skill_evals.vendor/.model  — which model produced this run (amends
--                                  ADR-0156/0140; a pre-existing gap that
--                                  becomes load-bearing once Gold can run one
--                                  skill against several models on the same
--                                  day and the history table must tell them
--                                  apart).
--   * skill_evals.status         — gains 'skipped' (a cadence tick that found
--                                  nothing changed and spent nothing).
--   * llm_usage.skill_id/.eval_kind — lets the Gold spend cap query "how much
--                                  has THIS skill's Gold runs cost this month",
--                                  which is not otherwise queryable.
--   * skill_gold_enrollment + skill_gold_targets — per-skill Gold enrollment
--                                  (cadence, shared spend cap) and the set of
--                                  target models it watches, each
--                                  independently content-hash-gated.
------------------------------------------------------------------------------

ALTER TABLE skill_evals ADD COLUMN IF NOT EXISTS vendor TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_evals ADD COLUMN IF NOT EXISTS model  TEXT NOT NULL DEFAULT '';

ALTER TABLE skill_evals DROP CONSTRAINT IF EXISTS skill_evals_status_check;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_status_check
  CHECK (status IN ('queued', 'running', 'passed', 'failed', 'error', 'skipped'));

ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS skill_id  UUID REFERENCES skills(id) ON DELETE SET NULL;
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS eval_kind TEXT;

CREATE TABLE IF NOT EXISTS skill_gold_enrollment (
  skill_id        UUID PRIMARY KEY REFERENCES skills(id) ON DELETE CASCADE,
  collective_id   UUID NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  enrolled_by     UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  cadence_days    INTEGER NOT NULL DEFAULT 7 CHECK (cadence_days BETWEEN 1 AND 90),
  -- Monthly, shared across every target model this skill watches (ADR-0146 §1).
  spend_cap_cents INTEGER NOT NULL DEFAULT 500 CHECK (spend_cap_cents >= 0),
  enrolled_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  paused          BOOLEAN NOT NULL DEFAULT false
);

-- One row per model an enrolled skill's Gold watches. At least one required
-- for enrollment to mean anything; enforced at the API layer, not a DB CHECK
-- (a transient zero-target state mid-edit is legitimate).
CREATE TABLE IF NOT EXISTS skill_gold_targets (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id          UUID        NOT NULL REFERENCES skill_gold_enrollment(skill_id) ON DELETE CASCADE,
  vendor            TEXT        NOT NULL,
  model             TEXT        NOT NULL,
  -- sha256(skill body + evals_json) as of THIS target's last completed run —
  -- the change-detection gate that skips a spend when nothing changed.
  last_content_hash TEXT        NOT NULL DEFAULT '',
  next_check_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  added_at          TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (skill_id, vendor, model)
);

CREATE INDEX IF NOT EXISTS idx_skill_gold_targets_due
  ON skill_gold_targets (next_check_at);
CREATE INDEX IF NOT EXISTS idx_llm_usage_skill_eval
  ON llm_usage (skill_id, eval_kind, occurred_at) WHERE skill_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_llm_usage_skill_eval;
DROP INDEX IF EXISTS idx_skill_gold_targets_due;
DROP TABLE IF EXISTS skill_gold_targets;
DROP TABLE IF EXISTS skill_gold_enrollment;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS eval_kind;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS skill_id;
ALTER TABLE skill_evals DROP CONSTRAINT IF EXISTS skill_evals_status_check;
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_status_check
  CHECK (status IN ('queued', 'running', 'passed', 'failed', 'error'));
ALTER TABLE skill_evals DROP COLUMN IF EXISTS model;
ALTER TABLE skill_evals DROP COLUMN IF EXISTS vendor;
-- +goose StatementEnd
