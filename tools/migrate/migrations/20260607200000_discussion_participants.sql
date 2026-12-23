-- +goose Up
-- ADR-0099: forum participation without the surface. An Associate never sees
-- the forum surface, but a Partner can draw THEIR OWN associate into one
-- discussion by @mention (the "quick intro"). The draw-in is recorded here —
-- a durable, auditable grant scoped to exactly one discussion. Mirrors
-- muted_discussions' shape.
CREATE TABLE IF NOT EXISTS discussion_participants (
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  partner_id    UUID        NOT NULL REFERENCES partners(id),
  discussion_id UUID        NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
  added_by      UUID        NOT NULL REFERENCES partners(id),
  added_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (partner_id, discussion_id)
);

-- Gate lookup: "is this member drawn into this discussion?"
CREATE INDEX IF NOT EXISTS idx_discussion_participants_discussion ON discussion_participants (discussion_id);

-- +goose Down
DROP TABLE IF EXISTS discussion_participants;
