-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0138 — Bronze smoke run eval engine. One row per eval attempt; the skill's
-- CURRENT grade is DERIVED from its latest passing row (no denormalised grade
-- column that can rot — consistent with ADR-0137's live-resolution stance).
------------------------------------------------------------------------------
CREATE TABLE skill_evals (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id      UUID        NOT NULL REFERENCES skills(id)       ON DELETE CASCADE,
  collective_id UUID        NOT NULL REFERENCES collectives(id)  ON DELETE CASCADE,
  -- kind is the ladder rung this attempt targeted; S2b only writes 'bronze'.
  kind          TEXT        NOT NULL DEFAULT 'bronze' CHECK (kind IN ('bronze', 'silver', 'gold')),
  -- outcome of the attempt: passed | failed (spec or run) | error (infra).
  status        TEXT        NOT NULL CHECK (status IN ('passed', 'failed', 'error')),
  -- whether the runtime actually injected the skill body into the run (ADR-0137
  -- composeSkillsContext) — the "it loaded" half of Bronze, observed directly.
  skill_loaded  BOOLEAN     NOT NULL DEFAULT false,
  -- the generic smoke prompt used and an excerpt of the model's reply ("here's
  -- what it did"); a human-readable reason when failed/errored.
  prompt        TEXT        NOT NULL DEFAULT '',
  output        TEXT        NOT NULL DEFAULT '',
  detail        TEXT        NOT NULL DEFAULT '',
  -- cost snapshot for the run (ADR-0117/0119): tokens + who paid.
  total_tokens  INTEGER     NOT NULL DEFAULT 0,
  key_source    TEXT        NOT NULL DEFAULT '',
  -- who clicked Run, for attribution + the "evals you ran" view.
  run_by        UUID        REFERENCES partners(id) ON DELETE SET NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

-- Latest-eval-per-skill lookups (the derived grade) and tenant scoping.
CREATE INDEX idx_skill_evals_skill      ON skill_evals (skill_id, created_at DESC);
CREATE INDEX idx_skill_evals_collective ON skill_evals (collective_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_evals;
-- +goose StatementEnd
