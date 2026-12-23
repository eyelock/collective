-- +goose Up
-- +goose StatementBegin
-- Skills become workspace-scoped; plugin membership via junction table.

-- Add workspace_id + collective_id to skills (backfill from plugins).
ALTER TABLE skills
  ADD COLUMN workspace_id  UUID REFERENCES workspaces(id) ON DELETE CASCADE,
  ADD COLUMN collective_id UUID REFERENCES collectives(id) ON DELETE CASCADE;

UPDATE skills sk
SET workspace_id  = pl.workspace_id,
    collective_id = pl.collective_id
FROM plugins pl
WHERE sk.plugin_id = pl.id;

ALTER TABLE skills
  ALTER COLUMN workspace_id  SET NOT NULL,
  ALTER COLUMN collective_id SET NOT NULL;

-- Drop old unique constraint and plugin_id FK.
ALTER TABLE skills DROP CONSTRAINT skills_plugin_id_name_key;
ALTER TABLE skills DROP COLUMN plugin_id;

-- New unique: name must be unique within a workspace.
ALTER TABLE skills ADD CONSTRAINT skills_workspace_id_name_key UNIQUE (workspace_id, name);

CREATE INDEX idx_skills_workspace ON skills (workspace_id);

-- Junction: a skill can belong to many plugins, a plugin can contain many skills.
CREATE TABLE plugin_skills (
  plugin_id UUID NOT NULL REFERENCES plugins(id)  ON DELETE CASCADE,
  skill_id  UUID NOT NULL REFERENCES skills(id)   ON DELETE CASCADE,
  PRIMARY KEY (plugin_id, skill_id)
);

CREATE INDEX idx_plugin_skills_plugin ON plugin_skills (plugin_id);
CREATE INDEX idx_plugin_skills_skill  ON plugin_skills (skill_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS plugin_skills;

ALTER TABLE skills DROP CONSTRAINT IF EXISTS skills_workspace_id_name_key;
DROP INDEX IF EXISTS idx_skills_workspace;

ALTER TABLE skills
  ADD COLUMN plugin_id UUID REFERENCES plugins(id) ON DELETE CASCADE;

-- We can't backfill on down (data is gone). Just make nullable.
ALTER TABLE skills
  DROP COLUMN IF EXISTS workspace_id,
  DROP COLUMN IF EXISTS collective_id;

ALTER TABLE skills ADD CONSTRAINT skills_plugin_id_name_key UNIQUE (plugin_id, name);
-- +goose StatementEnd
