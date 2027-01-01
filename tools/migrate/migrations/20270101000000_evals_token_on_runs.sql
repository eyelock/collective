-- +goose Up
-- Any scope text was accepted before this release. A token that already says
-- evals:run was made for the git address, so it must not open the eval routes:
-- workspace:read keeps what it had and adds nothing. Down does not put the text
-- back, because the older code does not read it.
UPDATE partner_tokens SET scope = 'workspace:read' WHERE scope = 'evals:run';

-- The evals:run token a run was started with (ADR-0198): a copy of its id and
-- name, not a foreign key, so that the record stays when the token is revoked.
ALTER TABLE skill_evals ADD COLUMN token_id UUID, ADD COLUMN token_name TEXT;
ALTER TABLE agent_evals ADD COLUMN token_id UUID, ADD COLUMN token_name TEXT;

-- +goose Down
ALTER TABLE agent_evals DROP COLUMN token_id, DROP COLUMN token_name;
ALTER TABLE skill_evals DROP COLUMN token_id, DROP COLUMN token_name;
