-- +goose Up
-- +goose StatementBegin
CREATE TABLE partner_integrations (
  id                    UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id         UUID        NOT NULL REFERENCES collectives(id),
  partner_id            UUID        NOT NULL REFERENCES partners(id),
  workspace_id          UUID        NOT NULL REFERENCES workspaces(id),
  adapter_type          TEXT        NOT NULL,
  display_name          TEXT        NOT NULL,
  credentials_encrypted BYTEA       NOT NULL,
  credentials_iv        BYTEA       NOT NULL,
  meta                  JSONB       NOT NULL DEFAULT '{}',
  created_at            TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (partner_id, adapter_type, display_name)
);

ALTER TABLE discussion_bindings
  ADD COLUMN partner_integration_id UUID    REFERENCES partner_integrations(id),
  ADD COLUMN container_id           TEXT,
  ADD COLUMN container_provisioned  BOOLEAN NOT NULL DEFAULT false;

ALTER TABLE task_bindings
  ADD COLUMN partner_integration_id UUID    REFERENCES partner_integrations(id),
  ADD COLUMN container_id           TEXT,
  ADD COLUMN container_provisioned  BOOLEAN NOT NULL DEFAULT false;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE task_bindings
  DROP COLUMN IF EXISTS container_provisioned,
  DROP COLUMN IF EXISTS container_id,
  DROP COLUMN IF EXISTS partner_integration_id;

ALTER TABLE discussion_bindings
  DROP COLUMN IF EXISTS container_provisioned,
  DROP COLUMN IF EXISTS container_id,
  DROP COLUMN IF EXISTS partner_integration_id;

DROP TABLE IF EXISTS partner_integrations;
-- +goose StatementEnd
