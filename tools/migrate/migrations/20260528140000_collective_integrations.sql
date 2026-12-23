-- +goose Up
-- Collective integration credentials (Slice A of the binding management plan).
--
-- Stores per-collective adapter configuration: Slack bot token, GitHub PAT,
-- webhook secrets, etc. One row per adapter per collective. Config is a JSONB
-- bag — structure is adapter-specific and opaque to the framework layer.
--
-- Production deployments should encrypt the config column at rest. For now
-- the column is plaintext, on par with env-var storage for dev.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS collective_integrations (
  id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID         NOT NULL REFERENCES collectives(id),
  adapter_type  TEXT         NOT NULL
                CHECK (adapter_type IN ('slack', 'github-issues', 'email')),
  config        JSONB        NOT NULL DEFAULT '{}',
  configured_by UUID         NOT NULL REFERENCES partners(id),
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, adapter_type)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_collective_integrations_collective
  ON collective_integrations (collective_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS collective_integrations;
-- +goose StatementEnd
