-- +goose Up
-- ADR-0109 — agent ownership transfer by nomination.
--
-- The input mechanism ADR-0106 parked: a partner offers their own agent up to
-- become collective-owned, a collective.admin approves. The same two-party shape
-- as partner-membership nominations (FR63, `nominations`) about a different
-- subject — so the same table shape. Tenant-first; composite FKs into the
-- (collective_id, id) keys (ADR-0067) so an agent/partner is always reached
-- within its own collective.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS agent_nominations (
  id            UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID NOT NULL REFERENCES collectives(id),
  agent_id      UUID NOT NULL,                 -- the partner-owned agent being offered up
  nominated_by  UUID NOT NULL,                 -- the owner (only the owner may nominate, #235)
  is_template   BOOLEAN NOT NULL DEFAULT false, -- proposed kind: false = constitutional singleton, true = copied-per-partner
  rationale     TEXT,
  status        TEXT NOT NULL DEFAULT 'pending' CHECK (status IN ('pending','approved','declined')),
  resolved_by   UUID,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  resolved_at   TIMESTAMPTZ,
  CONSTRAINT agent_nominations_agent_id_fkey
    FOREIGN KEY (collective_id, agent_id)     REFERENCES agents (collective_id, id)   ON DELETE CASCADE,
  CONSTRAINT agent_nominations_nominated_by_fkey
    FOREIGN KEY (collective_id, nominated_by) REFERENCES partners (collective_id, id),
  CONSTRAINT agent_nominations_resolved_by_fkey
    FOREIGN KEY (collective_id, resolved_by)  REFERENCES partners (collective_id, id)
);
-- +goose StatementEnd

-- Review-queue lookup by status.
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_agent_nominations_status ON agent_nominations (collective_id, status);
-- +goose StatementEnd

-- At most one open nomination per agent — re-offering a still-pending agent is a no-op collision.
-- +goose StatementBegin
CREATE UNIQUE INDEX IF NOT EXISTS uniq_agent_nominations_pending
  ON agent_nominations (collective_id, agent_id) WHERE status = 'pending';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS agent_nominations;
-- +goose StatementEnd
