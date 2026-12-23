-- +goose Up
-- Replay protection for inbound webhooks (ADR-0066 Slice E hardening).
--
-- Slack signs requests with a timestamp + body, so we reject events older
-- than 5 minutes (the existing slack.Webhook replay window). GitHub signs
-- only the body — the same signed payload accepted twice produces duplicate
-- processing. We mitigate by recording each X-GitHub-Delivery UUID and
-- rejecting repeats within a retention window.
--
-- Schema is generic across adapters so future webhook integrations can use
-- the same table.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS webhook_deliveries (
  id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  adapter_type  TEXT         NOT NULL,                -- "github-issues" | "slack" | ...
  delivery_id   TEXT         NOT NULL,                -- X-GitHub-Delivery, X-Slack-Request-Id, etc.
  received_at   TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (adapter_type, delivery_id)
);
-- +goose StatementEnd

-- +goose StatementBegin
-- Used for the periodic prune (older-than retention window).
CREATE INDEX IF NOT EXISTS idx_webhook_deliveries_received_at
  ON webhook_deliveries (received_at);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS webhook_deliveries;
-- +goose StatementEnd
