-- +goose Up
-- ADR-0134 — collectives own workspaces. A collective owns a single collective
-- workspace; its fixtures (collective-owned agents + the skills they compose)
-- live there and use the ordinary workspace/skill/key machinery. Supersedes
-- ADR-0094's "collective agent ⇒ workspace_id NULL" mechanism: a collective
-- agent now HAS a workspace_id (the collective workspace) and still NULL
-- owner_partner.
--
-- Order matters: the backfill (step 4) sets workspace_id on collective agents,
-- which violates the OLD agents_owner_scope_ownership CHECK (collective ⇒
-- workspace_id NULL), so that constraint is dropped (step 2) before the backfill
-- and re-added relaxed (step 5) after.

-- 1. The marker. workspaces gains owner_scope mirroring agents.owner_scope
-- (ADR-0094). Default 'partner' so every existing workspace keeps today's
-- meaning; the collective workspace is the only 'collective' row.
-- +goose StatementBegin
ALTER TABLE workspaces
  ADD COLUMN IF NOT EXISTS owner_scope TEXT NOT NULL DEFAULT 'partner'
  CHECK (owner_scope IN ('partner','collective'));
-- +goose StatementEnd

-- 2. Drop the old ownership CHECK so the backfill can set workspace_id on
-- collective agents.
-- +goose StatementBegin
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_owner_scope_ownership;
-- +goose StatementEnd

-- 3. Create one collective workspace per existing collective. The reserved slug
-- '__collective__' cannot collide with a partner workspace: partner workspaces
-- are slugged by username (00001_baseline.sql), and usernames / app-created
-- workspace slugs forbid the leading-underscore form (registry validSlug allows
-- only [a-z0-9-]; the username pattern is guarded against this reserved value).
-- +goose StatementBegin
INSERT INTO workspaces (collective_id, slug, display_name, owner_scope)
  SELECT id, '__collective__', 'Collective Workspace', 'collective'
  FROM collectives
ON CONFLICT (collective_id, slug) DO NOTHING;
-- +goose StatementEnd

-- 4. Backfill existing collective-owned agents into their collective workspace.
-- +goose StatementBegin
UPDATE agents a
  SET workspace_id = w.id
  FROM workspaces w
  WHERE a.owner_scope = 'collective'
    AND a.workspace_id IS NULL
    AND w.collective_id = a.collective_id
    AND w.owner_scope = 'collective';
-- +goose StatementEnd

-- 5. Re-add the relaxed ownership CHECK: a collective agent now HAS a
-- workspace_id (its collective workspace) and still NULL owner_partner.
-- +goose StatementBegin
ALTER TABLE agents ADD CONSTRAINT agents_owner_scope_ownership CHECK (
  (owner_scope = 'partner'    AND owner_partner IS NOT NULL AND workspace_id IS NOT NULL)
  OR
  (owner_scope = 'collective' AND owner_partner IS NULL     AND workspace_id IS NOT NULL)
);
-- +goose StatementEnd

-- +goose Down
-- Reverse in mirror order. The pre-0134 CHECK forced collective ⇒ workspace_id
-- NULL, so NULL the collective agents' workspace_id (and drop the collective
-- workspaces) before re-imposing it.
-- +goose StatementBegin
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_owner_scope_ownership;
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE agents a
  SET workspace_id = NULL
  FROM workspaces w
  WHERE a.owner_scope = 'collective'
    AND a.workspace_id = w.id
    AND w.owner_scope = 'collective';
-- +goose StatementEnd

-- Workspace keys are FK-bound to the workspace; drop them for the collective
-- workspaces being removed so the DELETE does not orphan/violate.
-- +goose StatementBegin
DELETE FROM workspace_keys wk
  USING workspaces w
  WHERE wk.workspace_id = w.id AND w.owner_scope = 'collective';
-- +goose StatementEnd

-- Role assignments scoped to a workspace are not FK-cascaded (scope_id is
-- generic), so clean them explicitly before the workspace rows go.
-- +goose StatementBegin
DELETE FROM role_assignments
  WHERE scope_type = 'workspace'
    AND scope_id IN (SELECT id FROM workspaces WHERE owner_scope = 'collective');
-- +goose StatementEnd

-- +goose StatementBegin
DELETE FROM workspaces WHERE owner_scope = 'collective';
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE agents ADD CONSTRAINT agents_owner_scope_ownership CHECK (
  (owner_scope = 'partner'    AND owner_partner IS NOT NULL AND workspace_id IS NOT NULL)
  OR
  (owner_scope = 'collective' AND owner_partner IS NULL     AND workspace_id IS NULL)
);
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE workspaces DROP COLUMN IF EXISTS owner_scope;
-- +goose StatementEnd
