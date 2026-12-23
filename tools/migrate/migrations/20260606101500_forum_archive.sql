-- +goose Up
-- Forum archive (soft-delete). Forums are never hard-DELETEd from the UI: the
-- row keeps its full audit trail (created_by, archived_by, timestamps) and a
-- future retention sweep owns any regulated hard removal — the same posture as
-- demand-signal retention (ADR-0035). Read paths filter archived_at IS NULL.
-- +goose StatementBegin
ALTER TABLE forums
  ADD COLUMN IF NOT EXISTS archived_at TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS archived_by UUID REFERENCES partners(id);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_forums_active
  ON forums (collective_id) WHERE archived_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_forums_active;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE forums
  DROP COLUMN IF EXISTS archived_by,
  DROP COLUMN IF EXISTS archived_at;
-- +goose StatementEnd
