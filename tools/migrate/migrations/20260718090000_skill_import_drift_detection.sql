-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0181 §Slice 2 — upstream drift detection for external skill imports.
--
-- last_checked_at gates the per-import re-check floor (a row is "due" only
-- when it was last checked longer ago than DRIFT_CHECK_MIN_INTERVAL_SECONDS).
-- drift_commit ('' = no known drift) records the upstream commit the recorded
-- source_ref currently resolves to when that differs from resolved_commit; it
-- is overwritten in place when upstream moves again (the ADR-0181 decay rule)
-- and cleared only by a re-import. drift_detected_at re-stamps on every
-- overwrite, not just the first detection.
------------------------------------------------------------------------------

ALTER TABLE skill_external_imports
  ADD COLUMN last_checked_at   TIMESTAMPTZ,
  ADD COLUMN drift_commit      TEXT NOT NULL DEFAULT '',
  ADD COLUMN drift_detected_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE skill_external_imports
  DROP COLUMN IF EXISTS last_checked_at,
  DROP COLUMN IF EXISTS drift_commit,
  DROP COLUMN IF EXISTS drift_detected_at;
-- +goose StatementEnd
