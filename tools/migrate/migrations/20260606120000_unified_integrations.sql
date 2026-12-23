-- +goose Up
-- ADR-0086: one integrations table, two owner scopes. partner_integrations
-- becomes `integrations`; collective-owned instances are rows with
-- owner_scope='collective' (creds encrypted under the COLLECTIVE's key — the
-- key table drops its workspace FK to serve per-scope-UUID keys). The
-- plaintext collective_integrations table is dropped, NOT ported: its rows
-- were unencrypted config and are re-registered through the encrypting UI.

-- +goose StatementBegin
ALTER TABLE workspace_keys DROP CONSTRAINT IF EXISTS workspace_keys_workspace_id_fkey;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE partner_integrations RENAME TO integrations;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations
  ADD COLUMN IF NOT EXISTS owner_scope TEXT NOT NULL DEFAULT 'partner'
    CHECK (owner_scope IN ('partner','collective')),
  ALTER COLUMN partner_id DROP NOT NULL,
  ALTER COLUMN workspace_id DROP NOT NULL;
-- +goose StatementEnd

-- Partner rows keep their identity columns; collective rows have neither.
-- +goose StatementBegin
ALTER TABLE integrations ADD CONSTRAINT integrations_owner_shape CHECK (
  (owner_scope = 'partner'    AND partner_id IS NOT NULL AND workspace_id IS NOT NULL) OR
  (owner_scope = 'collective' AND partner_id IS NULL     AND workspace_id IS NULL)
);
-- +goose StatementEnd

-- Collective-owned instances are unique by (collective, adapter, name); the
-- partner-scoped UNIQUE (partner_id, adapter_type, display_name) carries over
-- from the renamed table and ignores NULL partner_id rows.
-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS idx_integrations_collective_unique
  ON integrations (collective_id, adapter_type, display_name)
  WHERE owner_scope = 'collective';
-- +goose StatementEnd

-- +goose StatementBegin
DROP TABLE IF EXISTS collective_integrations;
-- +goose StatementEnd

-- +goose Down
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
DROP INDEX IF EXISTS idx_integrations_collective_unique;
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM integrations WHERE owner_scope = 'collective';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE integrations DROP CONSTRAINT IF EXISTS integrations_owner_shape;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE integrations
  DROP COLUMN IF EXISTS owner_scope,
  ALTER COLUMN partner_id SET NOT NULL,
  ALTER COLUMN workspace_id SET NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE integrations RENAME TO partner_integrations;
-- +goose StatementEnd
