-- +goose Up
-- Add external_ref to ticket_comments so inbound webhook events (GitHub
-- comment edits, deletes) can locate the right comment row to update or
-- tombstone. The reference is opaque to the framework — for GitHub it holds
-- the format "comment:{id}".
--
-- Nullable: comments created in Collective directly have no external ref.

-- +goose StatementBegin
ALTER TABLE ticket_comments
  ADD COLUMN IF NOT EXISTS external_ref TEXT;
-- +goose StatementEnd

-- +goose StatementBegin
-- Index lets the inbound resolver find a comment by its external_ref quickly.
-- Scope by collective_id to keep the index small.
CREATE INDEX IF NOT EXISTS idx_ticket_comments_external_ref
  ON ticket_comments (collective_id, external_ref)
  WHERE external_ref IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_ticket_comments_external_ref;
ALTER TABLE ticket_comments DROP COLUMN IF EXISTS external_ref;
-- +goose StatementEnd
