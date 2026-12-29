-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0186 §5 — evidence attaches to a version.
--
-- Bronze/Silver/Gold rows (skill_evals) and security scans name the skill
-- version they examined. Each writer sets it to the latest version of the skill
-- whose content_hash equals the hash it records, so the attribution always
-- agrees with the hash. Staleness stays on content_hash, which is the plaintext
-- identity: evidence for content you return to is fresh again.
--
-- NULL means no version holds that content: a queued Silver run (its hash is
-- known only on completion), a drift candidate not yet promoted, or a row
-- written before this migration. Nothing is backfilled.
--
-- Gold targets are enrolment config, not evidence; the Gold rows they produce
-- carry the version.
------------------------------------------------------------------------------
-- Composite on collective_id (ADR-0067): evidence can only name a version in
-- its own collective.
ALTER TABLE skill_evals
  ADD COLUMN skill_version_id UUID,
  ADD CONSTRAINT skill_evals_version_fk FOREIGN KEY (collective_id, skill_version_id)
    REFERENCES skill_versions (collective_id, id) ON DELETE CASCADE;
ALTER TABLE skill_security_scans
  ADD COLUMN skill_version_id UUID,
  ADD CONSTRAINT skill_security_scans_version_fk FOREIGN KEY (collective_id, skill_version_id)
    REFERENCES skill_versions (collective_id, id) ON DELETE CASCADE;

CREATE INDEX idx_skill_evals_version          ON skill_evals (skill_version_id);
CREATE INDEX idx_skill_security_scans_version ON skill_security_scans (skill_version_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_skill_security_scans_version;
DROP INDEX IF EXISTS idx_skill_evals_version;
ALTER TABLE skill_security_scans DROP COLUMN IF EXISTS skill_version_id;
ALTER TABLE skill_evals          DROP COLUMN IF EXISTS skill_version_id;
-- +goose StatementEnd
