-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- Track D: Collective Plugin Model — skills, encryption, PATs, YNH integration
-- ADR-0062
------------------------------------------------------------------------------

-- plugins: unit of ownership for agents + skills
CREATE TABLE plugins (
  id               UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id    UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  workspace_id     UUID        NOT NULL REFERENCES workspaces(id)  ON DELETE CASCADE,
  name             TEXT        NOT NULL,
  description      TEXT        NOT NULL DEFAULT '',
  version          TEXT        NOT NULL DEFAULT '0.1.0',
  primary_agent_id UUID        REFERENCES agents(id) ON DELETE SET NULL,
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (workspace_id, name)
);

CREATE INDEX idx_plugins_workspace  ON plugins (workspace_id);
CREATE INDEX idx_plugins_collective ON plugins (collective_id);

-- skills: encrypted instruction bodies in agentskills.io SKILL.md format.
-- frontmatter is the canonical source of truth for all skill metadata — stored
-- as JSONB so new spec keys are persisted without schema changes.
-- name is the filesystem slug; human description lives in frontmatter->>'description'.
CREATE TABLE skills (
  id             UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  plugin_id      UUID        NOT NULL REFERENCES plugins(id) ON DELETE CASCADE,
  name           TEXT        NOT NULL,
  body_encrypted BYTEA       NOT NULL,
  body_iv        BYTEA       NOT NULL,
  frontmatter    JSONB       NOT NULL DEFAULT '{}',
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (plugin_id, name)
);

CREATE INDEX idx_skills_plugin ON skills (plugin_id);

-- agent_skills: which skills are active on which agent within a plugin
CREATE TABLE agent_skills (
  agent_id UUID    NOT NULL REFERENCES agents(id)  ON DELETE CASCADE,
  skill_id UUID    NOT NULL REFERENCES skills(id)  ON DELETE CASCADE,
  enabled  BOOLEAN NOT NULL DEFAULT true,
  PRIMARY KEY (agent_id, skill_id)
);

-- workspace_keys: per-workspace AES-256-GCM key envelope (NFR6, NFR8).
-- key_ciphertext is the workspace key wrapped by COLLECTIVE_ROOT_KEY.
-- The raw workspace key is never stored in plaintext.
CREATE TABLE workspace_keys (
  workspace_id   UUID        PRIMARY KEY REFERENCES workspaces(id) ON DELETE CASCADE,
  key_ciphertext BYTEA       NOT NULL,
  algorithm      TEXT        NOT NULL DEFAULT 'AES-256-GCM',
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  rotated_at     TIMESTAMPTZ
);

-- partner_tokens: PATs for workspace git endpoint auth.
-- token_hash is sha256(token); the plaintext is returned once on creation and never stored.
-- expires_at is enforced on every lookup: expired tokens return 401.
CREATE TABLE partner_tokens (
  id           UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  partner_id   UUID        NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  name         TEXT        NOT NULL,
  token_hash   TEXT        NOT NULL UNIQUE,
  scope        TEXT        NOT NULL DEFAULT 'workspace:read',
  created_at   TIMESTAMPTZ NOT NULL DEFAULT now(),
  last_used_at TIMESTAMPTZ,
  expires_at   TIMESTAMPTZ
);

CREATE INDEX idx_partner_tokens_partner ON partner_tokens (partner_id);

-- agents gains:
--   plugin_id   — nullable link to the owning plugin
--   frontmatter — JSONB metadata (same extensible model as skills.frontmatter);
--                 rendered in the agent editor and written into agent.md at bundle time
ALTER TABLE agents
  ADD COLUMN plugin_id   UUID REFERENCES plugins(id) ON DELETE SET NULL,
  ADD COLUMN frontmatter JSONB NOT NULL DEFAULT '{}';

CREATE INDEX idx_agents_plugin ON agents (plugin_id) WHERE plugin_id IS NOT NULL;

-- RBAC: new permission slugs for the workspace scope.
-- workspace.owner and workspace.co_admin baselines were swept at baseline time,
-- so we insert the slugs and grant them explicitly here.
INSERT INTO permissions (slug, description) VALUES
  ('plugin:read',  'Read plugins and their agent/skill membership in own workspace'),
  ('plugin:write', 'Create, update, and delete plugins in own workspace'),
  ('skill:read',   'Read skill metadata and download decrypted skill bodies'),
  ('skill:write',  'Create and update skills within own workspace plugins'),
  ('token:write',  'Issue and revoke personal access tokens for the workspace git endpoint')
ON CONFLICT (slug) DO NOTHING;

-- Grant new slugs to workspace.owner and workspace.co_admin (system roles).
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.collective_id IS NULL
    AND r.slug IN ('workspace.owner', 'workspace.co_admin')
    AND p.slug IN ('plugin:read','plugin:write','skill:read','skill:write','token:write')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM permission_slugs
  WHERE slug IN ('plugin:read','plugin:write','skill:read','skill:write','token:write');

ALTER TABLE agents
  DROP COLUMN IF EXISTS frontmatter,
  DROP COLUMN IF EXISTS plugin_id;

DROP TABLE IF EXISTS partner_tokens;
DROP TABLE IF EXISTS workspace_keys;
DROP TABLE IF EXISTS agent_skills;
DROP TABLE IF EXISTS skills;
DROP TABLE IF EXISTS plugins;
-- +goose StatementEnd
