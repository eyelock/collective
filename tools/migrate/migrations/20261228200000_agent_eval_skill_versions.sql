-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0177 — an agent eval run names the skill versions it tested.
--
-- A list per run: [{skill_id, name, version_id, seq}]. It is a copy, not a
-- foreign key, so a run keeps saying what it tested after a skill is renamed or
-- deleted. NULL means no versions were recorded (a run from before this
-- migration, among others) and [] means the run had no skills. Nothing is
-- backfilled.
------------------------------------------------------------------------------
ALTER TABLE agent_evals ADD COLUMN skill_versions JSONB;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_evals DROP COLUMN IF EXISTS skill_versions;
-- +goose StatementEnd
