-- +goose Up
-- +goose StatementBegin
-- ADR-0067: agent_skills and plugin_skills join the composite tenant FK net,
-- so the database keeps each link inside one collective. Both gain a
-- collective_id, taken from the agent or plugin. A link whose skill is in
-- another collective cannot satisfy the constraint and is removed.
ALTER TABLE agent_skills ADD COLUMN collective_id UUID;
UPDATE agent_skills l SET collective_id = a.collective_id FROM agents a WHERE a.id = l.agent_id;
DELETE FROM agent_skills l USING skills sk
  WHERE sk.id = l.skill_id AND sk.collective_id <> l.collective_id;
ALTER TABLE agent_skills ALTER COLUMN collective_id SET NOT NULL;
ALTER TABLE agent_skills DROP CONSTRAINT agent_skills_agent_id_fkey;
ALTER TABLE agent_skills ADD CONSTRAINT agent_skills_agent_id_fkey
  FOREIGN KEY (collective_id, agent_id) REFERENCES agents (collective_id, id) ON DELETE CASCADE;
ALTER TABLE agent_skills DROP CONSTRAINT agent_skills_skill_id_fkey;
ALTER TABLE agent_skills ADD CONSTRAINT agent_skills_skill_id_fkey
  FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE CASCADE;

ALTER TABLE plugin_skills ADD COLUMN collective_id UUID;
UPDATE plugin_skills l SET collective_id = pl.collective_id FROM plugins pl WHERE pl.id = l.plugin_id;
DELETE FROM plugin_skills l USING skills sk
  WHERE sk.id = l.skill_id AND sk.collective_id <> l.collective_id;
ALTER TABLE plugin_skills ALTER COLUMN collective_id SET NOT NULL;
ALTER TABLE plugin_skills DROP CONSTRAINT plugin_skills_plugin_id_fkey;
ALTER TABLE plugin_skills ADD CONSTRAINT plugin_skills_plugin_id_fkey
  FOREIGN KEY (collective_id, plugin_id) REFERENCES plugins (collective_id, id) ON DELETE CASCADE;
ALTER TABLE plugin_skills DROP CONSTRAINT plugin_skills_skill_id_fkey;
ALTER TABLE plugin_skills ADD CONSTRAINT plugin_skills_skill_id_fkey
  FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id) ON DELETE CASCADE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_skills DROP CONSTRAINT agent_skills_agent_id_fkey;
ALTER TABLE agent_skills ADD CONSTRAINT agent_skills_agent_id_fkey
  FOREIGN KEY (agent_id) REFERENCES agents (id) ON DELETE CASCADE;
ALTER TABLE agent_skills DROP CONSTRAINT agent_skills_skill_id_fkey;
ALTER TABLE agent_skills ADD CONSTRAINT agent_skills_skill_id_fkey
  FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE CASCADE;
ALTER TABLE agent_skills DROP COLUMN collective_id;

ALTER TABLE plugin_skills DROP CONSTRAINT plugin_skills_plugin_id_fkey;
ALTER TABLE plugin_skills ADD CONSTRAINT plugin_skills_plugin_id_fkey
  FOREIGN KEY (plugin_id) REFERENCES plugins (id) ON DELETE CASCADE;
ALTER TABLE plugin_skills DROP CONSTRAINT plugin_skills_skill_id_fkey;
ALTER TABLE plugin_skills ADD CONSTRAINT plugin_skills_skill_id_fkey
  FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE CASCADE;
ALTER TABLE plugin_skills DROP COLUMN collective_id;
-- +goose StatementEnd
