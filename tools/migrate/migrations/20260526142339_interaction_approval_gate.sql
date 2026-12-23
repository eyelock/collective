-- +goose Up
-- Interaction approval gate (FR31, ADR-0054).
--
-- agents.requires_approval — owner toggle. When TRUE, a qualifying inbound
-- interaction (assistant / Partner-runtime) is parked instead of run.
--
-- pending_interactions — the deferred-invocation state, gateway-owned (mirrors
-- review_threads / consultancy_engagements). The lifecycle still emits outbox
-- events that project into the interactions read-model; this table holds the
-- transitionable state the gateway approves/stops. Its `id` is the public
-- interaction_id returned to the caller and the outbox_id of the gate events.

-- +goose StatementBegin
ALTER TABLE agents ADD COLUMN IF NOT EXISTS requires_approval BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS pending_interactions (
  id               UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id    UUID NOT NULL REFERENCES collectives(id),
  agent_id         UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  agent_name       TEXT NOT NULL,
  caller_partner   UUID NOT NULL REFERENCES partners(id),  -- who made the request
  owner_partner    UUID NOT NULL REFERENCES partners(id),  -- who approves / stops
  engagement_level TEXT NOT NULL,                          -- 'assistant' (the gated level)
  request_payload  JSONB NOT NULL,                         -- replayed verbatim on approve
  agent_snapshot   JSONB NOT NULL,                         -- agent invoke config as-of-request (ADR-0054 §4)
  status           TEXT NOT NULL DEFAULT 'pending_approval'
                   CHECK (status IN ('pending_approval','approved','stopped')),
  created_at       TIMESTAMPTZ NOT NULL DEFAULT now(),
  decided_at       TIMESTAMPTZ,
  decided_by       UUID REFERENCES partners(id),
  result_outbox_id UUID                                    -- the interaction.executed emitted on approve
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_pending_interactions_owner
  ON pending_interactions (owner_partner, created_at DESC) WHERE status = 'pending_approval';
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_pending_interactions_collective
  ON pending_interactions (collective_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS pending_interactions;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN IF EXISTS requires_approval;
-- +goose StatementEnd
