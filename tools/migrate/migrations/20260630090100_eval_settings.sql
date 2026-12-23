-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0140 §7 — configurable Silver rubric. Two tiers, mirroring the
-- collective_llm_defaults / partner_llm_defaults precedent (ADR-0119):
--   * collective_eval_settings — the collective FLOOR. silver_pass_threshold is
--                                what "Silver" means here; min_case_count blocks
--                                a Silver run with too few cases. One row per
--                                collective; absent = platform defaults.
--   * partner_eval_settings    — a Partner may raise their OWN threshold above the
--                                collective floor (stricter personal bar), never
--                                below it. One row per partner; absent = inherit.
-- Thresholds are fractions in [0,1] (0.60 = 60%). The applied value is resolved
-- live at submission and snapshotted into skill_evals.applied_threshold.
------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS collective_eval_settings (
  collective_id        UUID PRIMARY KEY REFERENCES collectives(id) ON DELETE CASCADE,
  silver_pass_threshold DOUBLE PRECISION NOT NULL DEFAULT 0.60
    CHECK (silver_pass_threshold >= 0 AND silver_pass_threshold <= 1),
  min_case_count       INTEGER NOT NULL DEFAULT 0 CHECK (min_case_count >= 0),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_by           UUID REFERENCES partners(id) ON DELETE SET NULL
);

CREATE TABLE IF NOT EXISTS partner_eval_settings (
  partner_id           UUID PRIMARY KEY REFERENCES partners(id) ON DELETE CASCADE,
  silver_pass_threshold DOUBLE PRECISION NOT NULL DEFAULT 0
    CHECK (silver_pass_threshold >= 0 AND silver_pass_threshold <= 1),
  updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS partner_eval_settings;
DROP TABLE IF EXISTS collective_eval_settings;
-- +goose StatementEnd
