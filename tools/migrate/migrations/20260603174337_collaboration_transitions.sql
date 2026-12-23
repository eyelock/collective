-- +goose Up
-- ADR-0074 slices 2–3 — the transition log (the spine). Every dial-change on a
-- collaboration is recorded as an ordered fact: when, which dial, the edge it
-- moved along (FROM the rung it deepened out of, TO the rung that now carries
-- it), and who/what turned the dial. Each row is a phase boundary billing and
-- recognition read off — the agent's rung free, the human's paid rung billing
-- from the mark forward.
--
-- from_id/to_id are TEXT (not UUID) because a rung's caller-facing id varies by
-- kind: an ask is keyed on its outbox id; a review on its thread id; a
-- consultancy on its engagement id. to_* is NULL for an in-place dial flip
-- (none in these slices — reserved). This is a deliberate polymorphic kind+id
-- reference (the ADR-0073 tickets pattern), NOT a single FK, since the rungs
-- live in different tables.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS collaboration_transitions (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID NOT NULL REFERENCES collectives(id),
  from_kind     TEXT NOT NULL CHECK (from_kind IN ('ask','question','review','consultancy','task','discussion','project')),
  from_id       TEXT NOT NULL,
  to_kind       TEXT,
  to_id         TEXT,
  dial          TEXT NOT NULL CHECK (dial IN ('handler','depth','parties')),
  from_value    TEXT NOT NULL,
  to_value      TEXT NOT NULL,
  actor_kind    TEXT NOT NULL CHECK (actor_kind IN ('partner','agent','system')),
  actor_id      UUID,
  reason        TEXT NOT NULL DEFAULT '',
  occurred_at   TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- The two reads: edges touching a rung as `from`, and as `to`. The transitions
-- read returns both halves so a rung in the middle of a chain surfaces both its
-- incoming and outgoing edge, oldest-first.
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_collab_transitions_from
  ON collaboration_transitions (collective_id, from_kind, from_id, occurred_at);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_collab_transitions_to
  ON collaboration_transitions (collective_id, to_kind, to_id, occurred_at);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS collaboration_transitions;
-- +goose StatementEnd
