-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0148 §2 — model-change staleness needs to tell a Silver run that pinned
-- an explicit target_vendor/target_model (ADR-0146 §3 amendment) apart from
-- one that rode the default resolution chain — only the latter can go stale
-- when the collective's default model changes out from under it.
------------------------------------------------------------------------------
ALTER TABLE skill_evals ADD COLUMN IF NOT EXISTS model_pinned BOOLEAN NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE skill_evals DROP COLUMN IF EXISTS model_pinned;
-- +goose StatementEnd
