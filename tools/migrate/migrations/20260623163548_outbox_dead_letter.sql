-- +goose Up
-- ADR-0129 — dead-letter substrate for the outbox drain (extends ADR-0012).
--
-- Before this, a poison event (a malformed payload, or one whose projection
-- INSERT always fails) stayed processed_at IS NULL forever: the logger retried
-- it every 500ms with no ceiling and no signal. attempts counts failed handle
-- attempts; failed_at marks an event dead-lettered — excluded from the pending
-- scan, surfaced by the integrity sweep; last_error keeps the most recent
-- failure reason for triage. A dead-lettered event is NOT processed_at-stamped:
-- "failed" and "succeeded" stay distinct terminal states.
-- +goose StatementBegin
ALTER TABLE outbox_events
  ADD COLUMN IF NOT EXISTS attempts   INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS failed_at  TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS last_error TEXT;
-- +goose StatementEnd

-- The drain scans pending = not-yet-processed AND not-dead-lettered. Replace the
-- processed_at-only partial index with one matching the new predicate so the
-- scan stays index-served.
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_outbox_unprocessed;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_outbox_pending
  ON outbox_events (created_at)
  WHERE processed_at IS NULL AND failed_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_outbox_pending;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_outbox_unprocessed
  ON outbox_events (created_at)
  WHERE processed_at IS NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE outbox_events
  DROP COLUMN IF EXISTS last_error,
  DROP COLUMN IF EXISTS failed_at,
  DROP COLUMN IF EXISTS attempts;
-- +goose StatementEnd
