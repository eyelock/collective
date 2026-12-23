-- +goose Up
-- channel: which release channel (ADR-0163) this collective's home box/DB
-- belongs to — 'prod' or 'edge'. NULL on non-split, single-box installs.
-- Reconciled on every deploy by provision-partner's converge loop (same
-- pattern as hostname), so it self-heals regardless of how a collective's
-- row got here. Consumed by the gateway's release-announce fan-out (ADR-0142,
-- ADR-0169) to exclude a collective whose row is stale for this box's channel
-- (e.g. left behind by a single-DB restore that predates the channel split).
ALTER TABLE collectives ADD COLUMN IF NOT EXISTS
    channel text CHECK (channel IN ('prod', 'edge') OR channel IS NULL);

-- +goose Down
ALTER TABLE collectives DROP COLUMN IF EXISTS channel;
