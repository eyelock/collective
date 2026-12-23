-- +goose Up
-- ADR-0141: live forum updates. The polling-fallback cadence is configurable
-- per collective (a freshness-vs-load knob); default 5s, bounded 2–60s.
ALTER TABLE collectives ADD COLUMN IF NOT EXISTS live_poll_seconds INT NOT NULL DEFAULT 5
  CHECK (live_poll_seconds BETWEEN 2 AND 60);

-- +goose Down
ALTER TABLE collectives DROP COLUMN IF EXISTS live_poll_seconds;
