-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0186 — Immutable skill versions.
--
-- A skill becomes an identity with append-only versions. The skills row keeps
-- its content columns as the editor's mutable WORKING COPY; skill_versions holds
-- frozen snapshots of it, and live_version_id names the one agents run.
-- Nothing ever updates a skill_versions row: libs/skillversions is the only
-- writer, and a test asserts no UPDATE of this table exists anywhere.
--
-- content_hash is the plaintext identity (libs/skills.ContentHash), computed in
-- Go when a version is created, because only Go holds the key to decrypt the
-- body. Skills that exist before this migration get a placeholder that can
-- never equal a real hash, and nothing is backfilled: evidence recorded against
-- them reads stale, and the editor shows them as having unpublished changes
-- until the owner makes them live. Agents run the same content as before.
--
-- The two foreign keys between skills and skill_versions are DEFERRABLE so a
-- skill and its first version are written in one transaction, in either order,
-- with live_version_id NOT NULL from the start. Every foreign key between
-- tenant tables is composite on collective_id (ADR-0067), so a version can
-- never belong to, or be pointed at by, a skill in another collective.
------------------------------------------------------------------------------
CREATE TABLE skill_versions (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id          UUID        NOT NULL,
  collective_id     UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  -- per-skill, monotonic, from 1
  seq               INTEGER     NOT NULL CHECK (seq >= 1),
  -- CASCADE, not SET NULL: versions only go with their skill, and SET NULL
  -- would have Postgres update a version row.
  parent_version_id UUID,
  name              TEXT        NOT NULL,
  frontmatter       JSONB       NOT NULL DEFAULT '{}',
  body_encrypted    BYTEA       NOT NULL,
  body_iv           BYTEA       NOT NULL,
  evals_json        JSONB,
  content_hash      TEXT        NOT NULL,
  created_by        UUID,
  note              TEXT        NOT NULL DEFAULT '',
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (skill_id, seq),
  CONSTRAINT skill_versions_cid_id_key UNIQUE (collective_id, id),
  CONSTRAINT skill_versions_skill_fk FOREIGN KEY (collective_id, skill_id)
    REFERENCES skills (collective_id, id) ON DELETE CASCADE DEFERRABLE INITIALLY DEFERRED,
  CONSTRAINT skill_versions_parent_fk FOREIGN KEY (collective_id, parent_version_id)
    REFERENCES skill_versions (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT skill_versions_created_by_fk FOREIGN KEY (collective_id, created_by)
    REFERENCES partners (collective_id, id) ON DELETE SET NULL (created_by)
);

CREATE INDEX idx_skill_versions_collective   ON skill_versions (collective_id);
CREATE INDEX idx_skill_versions_content_hash ON skill_versions (content_hash);

INSERT INTO skill_versions (skill_id, collective_id, seq, name, frontmatter, body_encrypted, body_iv, evals_json, content_hash, created_at)
SELECT id, collective_id, 1, name, COALESCE(frontmatter, '{}'), body_encrypted, body_iv, evals_json,
       'unhashed:' || id::text, updated_at
FROM skills;

ALTER TABLE skills ADD COLUMN live_version_id  UUID;
ALTER TABLE skills ADD COLUMN draft_version_id UUID;

UPDATE skills s SET live_version_id = v.id
FROM skill_versions v
WHERE v.skill_id = s.id AND v.seq = 1;

-- Agents and bundles know a skill by its LIVE version's name, which can differ
-- from the working copy's (a rename not yet made live, a rollback), so the live
-- name is kept on the row and is unique in a workspace too. A trigger keeps it,
-- so every writer of skills is covered.
ALTER TABLE skills ADD COLUMN live_name TEXT;
UPDATE skills SET live_name = name;
ALTER TABLE skills ALTER COLUMN live_name SET NOT NULL;
ALTER TABLE skills ADD CONSTRAINT skills_workspace_live_name_key UNIQUE (workspace_id, live_name);

CREATE FUNCTION skills_set_live_name() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  -- A new skill's first version is written after its row, from the row's name.
  NEW.live_name := COALESCE((SELECT name FROM skill_versions WHERE id = NEW.live_version_id), NEW.name);
  RETURN NEW;
END;
$$;
CREATE TRIGGER skills_live_name BEFORE INSERT OR UPDATE OF live_version_id ON skills
  FOR EACH ROW EXECUTE FUNCTION skills_set_live_name();

ALTER TABLE skills ALTER COLUMN live_version_id SET NOT NULL;
ALTER TABLE skills ADD CONSTRAINT skills_live_version_fk
  FOREIGN KEY (collective_id, live_version_id) REFERENCES skill_versions (collective_id, id)
  DEFERRABLE INITIALLY DEFERRED;
ALTER TABLE skills ADD CONSTRAINT skills_draft_version_fk
  FOREIGN KEY (collective_id, draft_version_id) REFERENCES skill_versions (collective_id, id)
  ON DELETE SET NULL (draft_version_id) DEFERRABLE INITIALLY DEFERRED;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TRIGGER IF EXISTS skills_live_name ON skills;
DROP FUNCTION IF EXISTS skills_set_live_name();
ALTER TABLE skills DROP CONSTRAINT IF EXISTS skills_workspace_live_name_key;
ALTER TABLE skills DROP COLUMN IF EXISTS live_name;
ALTER TABLE skills DROP CONSTRAINT IF EXISTS skills_draft_version_fk;
ALTER TABLE skills DROP CONSTRAINT IF EXISTS skills_live_version_fk;
ALTER TABLE skills DROP COLUMN IF EXISTS draft_version_id;
ALTER TABLE skills DROP COLUMN IF EXISTS live_version_id;
DROP TABLE IF EXISTS skill_versions;
-- +goose StatementEnd
