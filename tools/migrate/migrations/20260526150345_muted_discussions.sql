-- +goose Up
-- Phase 4 Track B (ADR-0059) — per-Partner thread mute.
--
-- Muting a discussion hides it from the muter's dashboard "your threads" feed
-- AND silences notifications about it (the notifier consults this table before
-- fanning out discussion_message / discussion_mention notifications). One row
-- per (partner, discussion); unmute deletes the row.
CREATE TABLE IF NOT EXISTS muted_discussions (
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  partner_id    UUID        NOT NULL REFERENCES partners(id),
  discussion_id UUID        NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
  muted_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (partner_id, discussion_id)
);

-- Lookup by partner (the notifier filters a recipient's mutes; the feed read
-- excludes the viewer's mutes).
CREATE INDEX IF NOT EXISTS idx_muted_discussions_partner ON muted_discussions (partner_id);

-- +goose Down
DROP TABLE IF EXISTS muted_discussions;
