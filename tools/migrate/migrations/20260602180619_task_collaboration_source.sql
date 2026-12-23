-- +goose Up
-- task ⇄ collaboration link (ADR-0073). A task (gateway ticket, ADR-0072) can be
-- spawned from a non-project collaboration — a review, consultancy, or discussion.
-- project_id already links tasks to a Project; this adds a polymorphic source for
-- the other collaboration kinds (a deliberate kind+id reference, NOT a single FK,
-- since the source rows live in different tables — review_threads /
-- consultancy_engagements / discussions). The pair is nullable: most tasks are
-- standalone or project-scoped and carry no source.
-- +goose StatementBegin
ALTER TABLE tickets
  ADD COLUMN IF NOT EXISTS source_kind TEXT
    CHECK (source_kind IS NULL OR source_kind IN ('review','consultancy','discussion')),
  ADD COLUMN IF NOT EXISTS source_id   UUID,
  -- both or neither: a kind without an id (or vice versa) is meaningless.
  ADD CONSTRAINT tickets_source_pair
    CHECK ((source_kind IS NULL) = (source_id IS NULL));
-- +goose StatementEnd

-- Index the source lookup used to list a collaboration's tasks
-- (WHERE collective_id = $1 AND source_kind = $2 AND source_id = $3).
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_tickets_source
  ON tickets (collective_id, source_kind, source_id)
  WHERE source_kind IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_tickets_source;
ALTER TABLE tickets
  DROP CONSTRAINT IF EXISTS tickets_source_pair,
  DROP COLUMN IF EXISTS source_kind,
  DROP COLUMN IF EXISTS source_id;
-- +goose StatementEnd
