-- +goose Up
-- ADR-0094 — agent ownership scopes: collective-owned agents.
--
-- An agent is owned EITHER by a partner (today's model) OR by the collective.
-- A collective-owned agent has no owner_partner and no workspace home — it
-- belongs to the tenant, not a workspace within it. collective_id stays NOT
-- NULL on every row (ADR-0014 tenant isolation is never relaxed).

-- owner_scope mirrors integrations.owner_scope (ADR-0086) — the proven
-- two-value column the codebase already reasons about. Default 'partner' so
-- every existing row keeps today's meaning.
-- +goose StatementBegin
ALTER TABLE agents
  ADD COLUMN IF NOT EXISTS owner_scope TEXT NOT NULL DEFAULT 'partner'
  CHECK (owner_scope IN ('partner','collective'));
-- +goose StatementEnd

-- Relax owner_partner / workspace_id to NULL-able, then a CHECK ties them to
-- the scope: partner ⇒ both NOT NULL; collective ⇒ both NULL.
-- +goose StatementBegin
ALTER TABLE agents ALTER COLUMN owner_partner DROP NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ALTER COLUMN workspace_id DROP NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD CONSTRAINT agents_owner_scope_ownership CHECK (
  (owner_scope = 'partner'    AND owner_partner IS NOT NULL AND workspace_id IS NOT NULL)
  OR
  (owner_scope = 'collective' AND owner_partner IS NULL     AND workspace_id IS NULL)
);
-- +goose StatementEnd

-- The unique key gains the scope. Partner agents keep their key unchanged —
-- the inline UNIQUE (collective_id, owner_partner, name) stands (NULLs are
-- distinct, so collective rows never collide on it). Collective agents get a
-- partial unique index on (collective_id, name) — names unique within the
-- collective scope.
-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uniq_agents_collective_scope_name
  ON agents (collective_id, name) WHERE owner_scope = 'collective';
-- +goose StatementEnd

-- Migrate the platform fixtures to collective ownership by their fixed UUIDs:
-- concierge (…0004), agent-builder (…0005), onboarding-guide (…0003). Only
-- ownership moves — fixed UUIDs and ACLs (open=full) are untouched. NULL the
-- owner_partner + workspace_id and flip the scope in lock-step (the CHECK
-- requires it). tell-me-a-joke (…0001) / tell-me-a-secret (…0002) do NOT move:
-- they become ADR-0095 seeded-per-partner templates, out of this ADR's scope.
-- +goose StatementBegin
UPDATE agents
  SET owner_scope   = 'collective',
      owner_partner = NULL,
      workspace_id  = NULL
  WHERE id IN (
    '10000000-0000-0000-0000-000000000003',  -- onboarding-guide
    '10000000-0000-0000-0000-000000000004',  -- concierge
    '10000000-0000-0000-0000-000000000005'   -- agent-builder
  );
-- +goose StatementEnd

-- A registry-checked permission for managing collective-owned agents, granted
-- to the collective.admin system role — the exact migration shape of
-- integration:manage (ADR-0086) / collective:admin (ADR-0088). The registry
-- enforces it on create/edit/withdraw of a collective-scoped agent; web shows
-- the affordances behind an IsCollectiveAdmin display hint only (ADR-0091).
-- +goose StatementBegin
INSERT INTO permissions (slug, description) VALUES
  ('agent:manage_collective', 'Create, edit, and withdraw collective-owned agents')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND p.slug = 'agent:manage_collective'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions WHERE permission_id IN
  (SELECT id FROM permissions WHERE slug = 'agent:manage_collective');
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM permissions WHERE slug = 'agent:manage_collective';
-- +goose StatementEnd

-- Restore the fixtures to Kai-owned partner scope before re-imposing the
-- ownership CHECK / NOT NULLs (so the columns satisfy the partner rule again).
-- +goose StatementBegin
UPDATE agents
  SET owner_scope   = 'partner',
      owner_partner = '00000000-0000-0000-0000-000000000001',
      workspace_id  = '1a000000-0000-0000-0000-000000000001'
  WHERE id IN (
    '10000000-0000-0000-0000-000000000003',
    '10000000-0000-0000-0000-000000000004',
    '10000000-0000-0000-0000-000000000005'
  );
-- +goose StatementEnd

-- +goose StatementBegin
DROP INDEX IF EXISTS uniq_agents_collective_scope_name;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_owner_scope_ownership;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ALTER COLUMN workspace_id SET NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ALTER COLUMN owner_partner SET NOT NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN IF EXISTS owner_scope;
-- +goose StatementEnd
