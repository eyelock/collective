-- +goose Up
-- ADR-0074 slices 2–3 — source linkage for the deepen-in-place chain. A review
-- can be opened FROM an agent-handled ask (the agent→human handoff), and a
-- consultancy can be proposed FROM a review (the free→paid graduation). Both
-- gain the same polymorphic source pair the tickets table already carries
-- (ADR-0073, migration 20260602180619): a nullable kind+id, both-or-neither,
-- partial-indexed. A deliberate kind+id reference (NOT a single FK), since the
-- source rungs live in different tables / id-spaces (an ask is keyed on its
-- outbox id, a review on its thread id).
--
-- source_id is TEXT (not UUID) because an ask's source id is its outbox id,
-- surfaced to callers as a string; keeping it TEXT lets a review point back at
-- an ask without a cast. A review's own id IS a UUID, so the consultancy's
-- source_id (when source_kind='review') is a UUID-shaped string.

-- reviews ⇐ ask (the agent→human handoff lands here).
-- +goose StatementBegin
ALTER TABLE review_threads
  ADD COLUMN IF NOT EXISTS source_kind TEXT
    CHECK (source_kind IS NULL OR source_kind IN ('ask','question')),
  ADD COLUMN IF NOT EXISTS source_id   TEXT,
  ADD CONSTRAINT review_threads_source_pair
    CHECK ((source_kind IS NULL) = (source_id IS NULL));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_review_threads_source
  ON review_threads (collective_id, source_kind, source_id)
  WHERE source_kind IS NOT NULL;
-- +goose StatementEnd

-- consultancies ⇐ review (the free→paid graduation lands here).
-- +goose StatementBegin
ALTER TABLE consultancy_engagements
  ADD COLUMN IF NOT EXISTS source_kind TEXT
    CHECK (source_kind IS NULL OR source_kind IN ('review','discussion','project')),
  ADD COLUMN IF NOT EXISTS source_id   TEXT,
  ADD CONSTRAINT consultancy_engagements_source_pair
    CHECK ((source_kind IS NULL) = (source_id IS NULL));
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_consultancy_engagements_source
  ON consultancy_engagements (collective_id, source_kind, source_id)
  WHERE source_kind IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_consultancy_engagements_source;
ALTER TABLE consultancy_engagements
  DROP CONSTRAINT IF EXISTS consultancy_engagements_source_pair,
  DROP COLUMN IF EXISTS source_kind,
  DROP COLUMN IF EXISTS source_id;
-- +goose StatementEnd
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_review_threads_source;
ALTER TABLE review_threads
  DROP CONSTRAINT IF EXISTS review_threads_source_pair,
  DROP COLUMN IF EXISTS source_kind,
  DROP COLUMN IF EXISTS source_id;
-- +goose StatementEnd
