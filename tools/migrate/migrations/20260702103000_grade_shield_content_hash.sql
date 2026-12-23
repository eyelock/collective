-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0148 — Grade/shield lifecycle: staleness invalidation.
--
-- Bronze/Silver/Gold (skill_evals) and the security shield
-- (skill_security_scans) each gain a content_hash column, stamped at write
-- time with libs/skills.ContentHash(body_encrypted, evals_json) — the same
-- hash Gold's sweep already computes (ADR-0146 §2). The grade/shield rollups
-- compare a row's stored hash against the skill's CURRENT hash to flag
-- `stale` without hiding or downgrading the badge (ADR-0148 §1).
--
-- Pre-migration rows backfill '' — a value that can never equal a real hash,
-- so existing history correctly reads as stale-by-default rather than
-- silently claiming freshness it cannot prove.
------------------------------------------------------------------------------
ALTER TABLE skill_evals          ADD COLUMN IF NOT EXISTS content_hash TEXT NOT NULL DEFAULT '';
ALTER TABLE skill_security_scans ADD COLUMN IF NOT EXISTS content_hash TEXT NOT NULL DEFAULT '';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE skill_security_scans DROP COLUMN IF EXISTS content_hash;
ALTER TABLE skill_evals          DROP COLUMN IF EXISTS content_hash;
-- +goose StatementEnd
