-- +goose Up
-- ADR-0082: the store→agent binding rung. store_bindings.context_kind gains 'agent'
-- (joining 'collaboration' and 'project'). An agent binding grounds an agent: the
-- agent's owner curates which crates (stores) the agent carries, and at export time
-- those stores' items travel in the YNH bundle under agents/<slug>/references/.
--
-- context_id for an agent binding is the agent's id (agents are addressed by id
-- throughout the API; there is no separate public id to mint, unlike a
-- collaboration's outbox_id). The original CHECK was inline + unnamed, so Postgres
-- auto-named it store_bindings_context_kind_check — drop-and-recreate it the same
-- way the s3 backend migration widened stores_backend_check.
-- +goose StatementBegin
ALTER TABLE store_bindings DROP CONSTRAINT IF EXISTS store_bindings_context_kind_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings ADD CONSTRAINT store_bindings_context_kind_check
  CHECK (context_kind IN ('collaboration','project','agent'));
-- +goose StatementEnd

-- +goose Down
-- Drop any agent bindings first so the narrowed CHECK can be re-applied.
-- +goose StatementBegin
DELETE FROM store_bindings WHERE context_kind = 'agent';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings DROP CONSTRAINT IF EXISTS store_bindings_context_kind_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings ADD CONSTRAINT store_bindings_context_kind_check
  CHECK (context_kind IN ('collaboration','project'));
-- +goose StatementEnd
