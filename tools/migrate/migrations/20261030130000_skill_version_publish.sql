-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0186 §4 — switching live is explicit, logged and reversible.
--
-- skill:publish moves a skill's live version (make a draft live, or roll back
-- to an earlier one). It is separate from skill:write on purpose: an editor
-- can change the working copy and run evals on it, but only the owner decides
-- what agents run. workspace.owner holds it; workspace.co_admin does not.
-- Collective-owned skills are published by a collective admin
-- (agent:manage_collective), the same gate that edits them (ADR-0134).
--
-- skill_version_transitions is the switch log, in the ADR-0074 transition
-- shape. Rows are appended by libs/skillversions.MakeLive and never changed.
-- from_version_id is NULL only for a skill's first version.
------------------------------------------------------------------------------
INSERT INTO permissions (slug, description) VALUES
  ('skill:publish', 'Choose which version of a skill is live: make a draft live, or roll back')
ON CONFLICT (slug) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.collective_id IS NULL
    AND r.slug = 'workspace.owner'
    AND p.slug = 'skill:publish'
ON CONFLICT DO NOTHING;

CREATE TABLE skill_version_transitions (
  id              UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id        UUID NOT NULL,
  collective_id   UUID NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  from_version_id UUID,
  to_version_id   UUID NOT NULL,
  actor_kind      TEXT NOT NULL CHECK (actor_kind IN ('partner', 'system')),
  -- No FK: the log keeps who switched even after the partner is gone.
  actor_id        UUID,
  reason          TEXT NOT NULL DEFAULT '',
  occurred_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  -- Composite on collective_id (ADR-0067).
  CONSTRAINT skill_version_transitions_skill_fk FOREIGN KEY (collective_id, skill_id)
    REFERENCES skills (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT skill_version_transitions_from_fk FOREIGN KEY (collective_id, from_version_id)
    REFERENCES skill_versions (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT skill_version_transitions_to_fk FOREIGN KEY (collective_id, to_version_id)
    REFERENCES skill_versions (collective_id, id) ON DELETE CASCADE
);

CREATE INDEX idx_skill_version_transitions_skill
  ON skill_version_transitions (skill_id, occurred_at DESC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_version_transitions;
DELETE FROM role_permissions
  WHERE permission_id IN (SELECT id FROM permissions WHERE slug = 'skill:publish');
DELETE FROM permissions WHERE slug = 'skill:publish';
-- +goose StatementEnd
