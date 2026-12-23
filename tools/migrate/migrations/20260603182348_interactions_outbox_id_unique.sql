-- +goose Up
-- D3 — UNIQUE(outbox_id) on interactions, the idempotency guard the logger's top
-- comment always intended (UNIQUE(outbox_id) + ON CONFLICT DO NOTHING). The
-- logger drains the outbox at-least-once, so a re-run over an already-processed
-- event could double-insert; this index makes the second insert a no-op
-- (paired with ON CONFLICT (outbox_id) DO NOTHING in the logger INSERT).
--
-- Dedupe first: at-least-once delivery before this guard could already have
-- landed the same outbox_id twice. Keep the EARLIEST recorded_at row per
-- outbox_id and delete the rest, so the unique index can be created.
-- +goose StatementBegin
DELETE FROM interactions a
USING interactions b
WHERE a.outbox_id = b.outbox_id
  AND (a.recorded_at, a.id) > (b.recorded_at, b.id);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS interactions_outbox_id_key
  ON interactions (outbox_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS interactions_outbox_id_key;
-- +goose StatementEnd
