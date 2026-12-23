-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0152 — External skill import: git-source tracking, static-conformance-
-- gated (S8b slice 1).
--
-- import_status is the quarantine gate: 'native' (default) covers every
-- pre-existing skill (authored in the IDE or copied via S8) and is
-- unaffected by this change. An external import inserts as 'scanning',
-- excluded from every attach/list/bundle surface, and is flipped to
-- 'active' (scan clean) or deleted outright (scan flagged/inconclusive) by
-- gateway's FinalizeScan — no manual override in this slice.
--
-- skill_external_imports is provenance only — source URL/ref/resolved
-- commit/in-repo path — never a live link the runtime resolves through
-- (mirrors ADR-0147's imported_from_skill_id precedent).
------------------------------------------------------------------------------
ALTER TABLE skills ADD COLUMN IF NOT EXISTS import_status TEXT NOT NULL DEFAULT 'native'
  CHECK (import_status IN ('native', 'scanning', 'active', 'rejected'));

CREATE TABLE IF NOT EXISTS skill_external_imports (
  skill_id        UUID        PRIMARY KEY REFERENCES skills(id) ON DELETE CASCADE,
  source_url      TEXT        NOT NULL,
  source_ref      TEXT        NOT NULL DEFAULT '',
  resolved_commit TEXT        NOT NULL,
  skill_path      TEXT        NOT NULL DEFAULT '',
  imported_by     UUID        NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  imported_at     TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_external_imports;
ALTER TABLE skills DROP COLUMN IF EXISTS import_status;
-- +goose StatementEnd
