-- +goose Up
-- ADR-0080: partner-level preferences store — a per-partner namespaced KV holding
-- UI/session state that should follow the person across devices and sessions
-- (onboarding dismissal, stream filters, drawer state). Mirrors consent_preferences
-- (ADR-0056): partner-owned, self-only, collective-scoped. Partner rows are already
-- per-collective (ADR-0016) so partner_id is sufficient; collective_id rides along
-- for tenant-scoped reads. Keys are validated against a code allowlist in the
-- registry handler — the table itself stays open so adding a key is a one-line
-- registry change with no migration.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS partner_preferences (
  partner_id    UUID        NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  key           TEXT        NOT NULL,
  value         JSONB       NOT NULL,
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (partner_id, key)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_partner_preferences_partner
  ON partner_preferences (partner_id, collective_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS partner_preferences;
-- +goose StatementEnd
