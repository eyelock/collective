-- +goose Up
-- ADR-0180 S5: retire adapter_type now that every reader dispatches on
-- (kind, enabled_spines) instead. Uniqueness moves from
-- (owner, adapter_type, display_name) to (owner, kind, display_name) — a
-- narrower key, since collapsing github's three legacy adapter_types onto
-- one kind means a partner who held e.g. a github-issues row and a
-- github-discussions row with the SAME display_name would collide under the
-- new constraint. Dedupe those collisions by suffixing the second-and-later
-- row's name before the constraint is added — never dropping data.

-- +goose StatementBegin
WITH ranked AS (
  SELECT id, row_number() OVER (
    PARTITION BY partner_id, kind, display_name
    ORDER BY created_at, id
  ) AS rn
  FROM integrations
  WHERE owner_scope = 'partner'
)
UPDATE integrations i
SET display_name = i.display_name || ' (' || ranked.rn || ')'
FROM ranked
WHERE i.id = ranked.id AND ranked.rn > 1;
-- +goose StatementEnd

-- +goose StatementBegin
WITH ranked AS (
  SELECT id, row_number() OVER (
    PARTITION BY collective_id, kind, display_name
    ORDER BY created_at, id
  ) AS rn
  FROM integrations
  WHERE owner_scope = 'collective'
)
UPDATE integrations i
SET display_name = i.display_name || ' (' || ranked.rn || ')'
FROM ranked
WHERE i.id = ranked.id AND ranked.rn > 1;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP CONSTRAINT partner_integrations_partner_id_adapter_type_display_name_key;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ADD CONSTRAINT integrations_partner_kind_display_name_key
  UNIQUE (partner_id, kind, display_name);
-- +goose StatementEnd

-- +goose StatementBegin
DROP INDEX idx_integrations_collective_unique;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX idx_integrations_collective_kind_unique
  ON integrations (collective_id, kind, display_name) WHERE owner_scope = 'collective';
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP COLUMN adapter_type;
-- +goose StatementEnd

-- +goose Down
-- Rollback is lossy: the three github legacy adapter_types collapsed onto
-- one kind, so a restored adapter_type can only be the kind's own name for
-- github rows (not which of github-issues/github-discussions/github-repo the
-- row originally was) — acceptable for a down migration, never for Up.

-- +goose StatementBegin
ALTER TABLE integrations ADD COLUMN adapter_type TEXT;
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE integrations SET adapter_type = kind;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ALTER COLUMN adapter_type SET NOT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
DROP INDEX idx_integrations_collective_kind_unique;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE UNIQUE INDEX idx_integrations_collective_unique
  ON integrations (collective_id, adapter_type, display_name) WHERE owner_scope = 'collective';
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP CONSTRAINT integrations_partner_kind_display_name_key;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ADD CONSTRAINT partner_integrations_partner_id_adapter_type_display_name_key
  UNIQUE (partner_id, adapter_type, display_name);
-- +goose StatementEnd
