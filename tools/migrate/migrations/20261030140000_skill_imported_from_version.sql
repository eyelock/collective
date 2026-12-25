-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0186 §7 — a marketplace install records the version it copied.
--
-- imported_from_skill_id says which skill a copy came from; the source keeps
-- changing after that, so it can't say what was copied. imported_from_version_id
-- names the source's live version at install time, whose content is the copy's
-- first version byte for byte (same plaintext, frontmatter and evals, so the
-- same content_hash). Display-only provenance like imported_grade: nothing
-- follows it back to the source, and it is cleared if that version is removed.
------------------------------------------------------------------------------
ALTER TABLE skills ADD COLUMN imported_from_version_id UUID;

-- Composite on collective_id (ADR-0067).
ALTER TABLE skills ADD CONSTRAINT skills_imported_from_version_fk
  FOREIGN KEY (collective_id, imported_from_version_id) REFERENCES skill_versions (collective_id, id)
  ON DELETE SET NULL (imported_from_version_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE skills DROP CONSTRAINT IF EXISTS skills_imported_from_version_fk;
ALTER TABLE skills DROP COLUMN IF EXISTS imported_from_version_id;
-- +goose StatementEnd
