-- +goose Up
-- Schedule spine S4 (ADR-0162 §6, epic #494): inbound calendar adapters
-- (iCal feed + CalDAV) + the auto-confirm notch. Additive-only.
--
-- consecutive_poll_failures / last_polled_at are generic integrations
-- bookkeeping (harmless for every other adapter type, always 0/NULL) used
-- only by the calendar poll loop's fail-closed threshold: a live integration
-- whose poll keeps failing must flip its partner back to human confirmation
-- rather than silently going stale (epic #494 item 5).
-- +goose StatementBegin
ALTER TABLE integrations
  ADD COLUMN IF NOT EXISTS consecutive_poll_failures INT NOT NULL DEFAULT 0,
  ADD COLUMN IF NOT EXISTS last_polled_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE integrations
  DROP COLUMN IF EXISTS consecutive_poll_failures,
  DROP COLUMN IF EXISTS last_polled_at;
-- +goose StatementEnd
