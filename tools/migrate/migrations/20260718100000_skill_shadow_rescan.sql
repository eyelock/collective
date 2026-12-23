-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0181 §Slice 3 — shadow re-scan: stage a drifted candidate's content and
-- scan it before the Partner decides to take the update.
--
-- candidate_state is the cross-service handoff (registry stages, gateway
-- dispatches/scans): '' = no candidate staged; 'staged' = fetched + passed
-- static validation, awaiting gateway's dispatch sweep; 'scanning' = shield
-- scan enqueued; 'resolved' = scan terminal (candidate_* content still
-- present iff the verdict was clean — cleared on flagged/inconclusive).
--
-- candidate_body_encrypted/candidate_body_iv follow the same ADR-0062
-- workspace-key encryption as skills.body_encrypted/body_iv — registry
-- writes this (it already owns that encrypt path), gateway reads it (it
-- already holds the same keyStore for its own eval/scan loaders).
--
-- shadow_scan_id points at the skill_security_scans row scanning/resolving
-- this candidate. Promotion flips that scan's is_shadow to false and makes
-- it the skill's scan-of-record rather than inserting a second one.
------------------------------------------------------------------------------

ALTER TABLE skill_external_imports
  ADD COLUMN candidate_state          TEXT NOT NULL DEFAULT ''
      CHECK (candidate_state IN ('', 'staged', 'scanning', 'resolved')),
  ADD COLUMN candidate_frontmatter    JSONB,
  ADD COLUMN candidate_body_encrypted BYTEA,
  ADD COLUMN candidate_body_iv        BYTEA,
  ADD COLUMN candidate_evals_json     JSONB,
  ADD COLUMN shadow_scan_id           UUID;

ALTER TABLE skill_security_scans
  ADD COLUMN is_shadow        BOOLEAN NOT NULL DEFAULT false,
  ADD COLUMN candidate_commit TEXT    NOT NULL DEFAULT '';

-- Added after skill_security_scans gains the column above, in this same
-- migration — the FK couldn't exist until now.
ALTER TABLE skill_external_imports
  ADD CONSTRAINT skill_external_imports_shadow_scan_fkey
  FOREIGN KEY (shadow_scan_id) REFERENCES skill_security_scans(id) ON DELETE SET NULL;

-- The shield rollup (registry's SkillLifecycle) must never read a shadow
-- scan's clean verdict as the LIVE skill's own audited-clean status.
CREATE INDEX idx_skill_security_scans_shadow ON skill_security_scans (skill_id, is_shadow);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_skill_security_scans_shadow;
ALTER TABLE skill_external_imports DROP CONSTRAINT IF EXISTS skill_external_imports_shadow_scan_fkey;
ALTER TABLE skill_security_scans
  DROP COLUMN IF EXISTS is_shadow,
  DROP COLUMN IF EXISTS candidate_commit;
ALTER TABLE skill_external_imports
  DROP COLUMN IF EXISTS candidate_state,
  DROP COLUMN IF EXISTS candidate_frontmatter,
  DROP COLUMN IF EXISTS candidate_body_encrypted,
  DROP COLUMN IF EXISTS candidate_body_iv,
  DROP COLUMN IF EXISTS candidate_evals_json,
  DROP COLUMN IF EXISTS shadow_scan_id;
-- +goose StatementEnd
