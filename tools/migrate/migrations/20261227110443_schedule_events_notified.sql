-- +goose Up
-- schedule_events.recorded_at is the writing transaction's start, not its
-- commit. A reader that remembers the latest recorded_at it has read never reads
-- an event whose transaction began earlier and committed later, so the notifier
-- marks each row it has handled instead (collective #226).

-- +goose StatementBegin
ALTER TABLE schedule_events ADD COLUMN IF NOT EXISTS notified_at TIMESTAMPTZ;
-- +goose StatementEnd

-- Rows at or behind the old checkpoint count as handled, so an upgrade does not
-- go back over history.
-- +goose StatementBegin
UPDATE schedule_events e SET notified_at = now()
  FROM notifier_checkpoint c
 WHERE c.consumer = 'notifier-schedule'
   AND e.recorded_at <= c.last_recorded_at
   AND e.notified_at IS NULL;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_schedule_events_unnotified
  ON schedule_events (recorded_at) WHERE notified_at IS NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_schedule_events_unnotified;
ALTER TABLE schedule_events DROP COLUMN IF EXISTS notified_at;
-- +goose StatementEnd
