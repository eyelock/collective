-- +goose Up
-- +goose StatementBegin
-- Data-portability export jobs (GDPR Art. 20, #326). Mirrors deletion_requests'
-- shape (a queued self-service data-rights action) but the artifact is an
-- archive rather than a purge, so it needs a blob + an expiry instead of a
-- deleted_count. The id itself is the download token — opaque/unguessable
-- (default gen_random_uuid()), never surfaced sequentially, and ownership is
-- still checked server-side on every download (defense in depth, ADR-0057 §).
CREATE TABLE IF NOT EXISTS data_export_requests (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  partner_id     UUID NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  status         TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','processing','completed','failed')),
  requested_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at   TIMESTAMPTZ,
  -- NULL until the worker picks a TTL on completion (7 days, data_export.go).
  expires_at     TIMESTAMPTZ,
  -- The archive itself: a zip of one JSON file per domain. Stored as a blob
  -- (no existing app-level object-storage abstraction to reuse — ADR-0108's S3
  -- store is a backup-specific path, not a general file service) associated
  -- with this row; a periodic sweep clears both the blob and the row past
  -- expires_at (data_export_worker.go).
  archive        BYTEA,
  archive_size   BIGINT,
  error_msg      TEXT
);

CREATE INDEX IF NOT EXISTS idx_data_export_requests_partner
  ON data_export_requests (collective_id, partner_id, requested_at DESC);

-- Claim query scans pending rows; a partial index keeps that cheap as the
-- table accumulates completed/expired history.
CREATE INDEX IF NOT EXISTS idx_data_export_requests_pending
  ON data_export_requests (requested_at) WHERE status = 'pending';

CREATE INDEX IF NOT EXISTS idx_data_export_requests_expires
  ON data_export_requests (expires_at) WHERE expires_at IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS data_export_requests;
-- +goose StatementEnd
