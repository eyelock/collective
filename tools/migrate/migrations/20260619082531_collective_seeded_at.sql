-- +goose Up
-- Demo-seed idempotency, recorded IN the database (ADR-0112). The c0 demo seed
-- was gated only by a filesystem marker (/var/lib/collective/seeded-<slug>) on
-- the box's EPHEMERAL root volume — so a box rebuild (fresh root) or a DR restore
-- onto a fresh data volume lost the marker while the DB still held the seed, and
-- the seed re-ran, duplicating demo rows. seeded_at lives with the data: it
-- survives a box replace (persistent volume) AND a pgBackRest restore, so seed.sh
-- can skip authoritatively. NULL = not seeded; a real collective is simply never
-- set. Nullable + no default → zero impact on existing rows and on the inserts in
-- provision-collective (which name their columns explicitly).
-- +goose StatementBegin
ALTER TABLE collectives
  ADD COLUMN IF NOT EXISTS seeded_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE collectives
  DROP COLUMN IF EXISTS seeded_at;
-- +goose StatementEnd
