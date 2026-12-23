-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- Deletion requests (FR76 — EU AI Act compliance, ADR-0057)
--   A Partner can request erasure of their interaction history. The registry
--   background worker processes pending requests: deletes interactions,
--   outbox_events referenced by those interactions, and usage_aggregates for
--   the caller. This is a hard delete (not soft-delete) — compliance requires
--   genuine erasure.
------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS deletion_requests (
  id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID        NOT NULL REFERENCES collectives(id),
  partner_id     UUID        NOT NULL,
  scope          TEXT        NOT NULL CHECK (scope IN ('interaction_history')),
  status         TEXT        NOT NULL DEFAULT 'pending'
                             CHECK (status IN ('pending','processing','completed','failed')),
  deleted_count  INT,
  error_msg      TEXT,
  requested_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  processed_at   TIMESTAMPTZ
);

CREATE INDEX IF NOT EXISTS idx_deletion_requests_partner
  ON deletion_requests (collective_id, partner_id, requested_at DESC);

CREATE INDEX IF NOT EXISTS idx_deletion_requests_pending
  ON deletion_requests (status)
  WHERE status IN ('pending','processing');
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS deletion_requests;
-- +goose StatementEnd
