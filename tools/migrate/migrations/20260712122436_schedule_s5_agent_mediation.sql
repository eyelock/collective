-- +goose Up
-- Schedule spine S5 (ADR-0162 §2/§4, epic #494 item 7): the agent-mediated
-- confirm notch. Additive-only.
--
-- agents.schedule_grant is owner metadata (mirrors requires_approval) — the
-- Partner explicitly designates ONE of their own agents as their scheduling
-- front desk. schedule_settings.agent_id is only meaningful while
-- confirmation_mode='agent'; the settings PUT handler resolves and stores it
-- itself (fail-closed if the owner has no granted agent), never trusting a
-- client-supplied id.
--
-- OQ7 (settled, see ADR-0162 addendum, per-relationship — first concrete
-- instance of ADR-0160 OQ2's trust matrix): the policy grain is bookee
-- partner x booker partner, not per-partner. schedule_agent_relationship_policies
-- carries only explicit overrides; a relationship with no row is
-- 'answer_only' by construction (fail-closed default, no global switch).
--
-- bookings.escalated_to_human is the §2 fail-open invariant made durable: once
-- set, it never reverts for that booking, regardless of later policy changes.
-- bookings.confirmed_by_agent_id is the audit trail (ADR-0168's
-- owner-attributed convention applied here) — set only on the
-- confirm-within-policy path, never touched by a human-issued decision.

-- +goose StatementBegin
ALTER TABLE agents
  ADD COLUMN IF NOT EXISTS schedule_grant BOOLEAN NOT NULL DEFAULT FALSE;
-- +goose StatementEnd

-- +goose StatementBegin
-- 'escalated' rides the same notification feed as hold/confirmed/declined/
-- cancelled — the bookee's human attention is exactly what "ask for a human"
-- (ADR-0162 §2's fail-open invariant) needs to surface.
ALTER TABLE schedule_events DROP CONSTRAINT IF EXISTS schedule_events_event_type_check;
ALTER TABLE schedule_events ADD CONSTRAINT schedule_events_event_type_check
  CHECK (event_type IN ('hold', 'confirmed', 'declined', 'cancelled', 'escalated'));
-- +goose StatementEnd

-- +goose StatementBegin
-- agent_id only — the sub-level (answer_only/confirm_within_policy) is NOT a
-- partner-wide setting; it lives per-relationship below.
ALTER TABLE schedule_settings
  ADD COLUMN IF NOT EXISTS agent_id UUID REFERENCES agents(id);
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE bookings
  ADD COLUMN IF NOT EXISTS escalated_to_human BOOLEAN NOT NULL DEFAULT FALSE,
  ADD COLUMN IF NOT EXISTS confirmed_by_agent_id UUID REFERENCES agents(id);
-- +goose StatementEnd

-- +goose StatementBegin
-- The requester<->agent<->bookee Q&A thread on a hold. sender_kind='agent'
-- rows carry agent_id (never a partner_id) so a reply is always attributable
-- to the agent, never silently to the bookee (ADR-0168 convention).
CREATE TABLE IF NOT EXISTS booking_messages (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID        NOT NULL REFERENCES collectives(id),
  booking_id        UUID        NOT NULL,
  sender_kind       TEXT        NOT NULL CHECK (sender_kind IN ('requester', 'bookee', 'agent')),
  sender_partner_id UUID,
  agent_id          UUID        REFERENCES agents(id),
  body              TEXT        NOT NULL CHECK (btrim(body) <> ''),
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT booking_messages_booking_fkey
    FOREIGN KEY (collective_id, booking_id) REFERENCES bookings (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT booking_messages_sender_pair
    CHECK ((sender_kind = 'agent') = (agent_id IS NOT NULL))
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_booking_messages_booking
  ON booking_messages (booking_id, created_at);
-- +goose StatementEnd

-- +goose StatementBegin
-- OQ7's settled grain: bookee x booker. No row = 'answer_only' (fail-closed
-- default) — this table only ever carries explicit overrides a bookee grants
-- to a specific booker, never a global "confirm for everyone" switch.
CREATE TABLE IF NOT EXISTS schedule_agent_relationship_policies (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID        NOT NULL REFERENCES collectives(id),
  bookee_partner_id UUID        NOT NULL,
  booker_partner_id UUID        NOT NULL,
  level             TEXT        NOT NULL CHECK (level IN ('answer_only', 'confirm_within_policy')),
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT schedule_agent_relationship_policies_bookee_fkey
    FOREIGN KEY (collective_id, bookee_partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT schedule_agent_relationship_policies_booker_fkey
    FOREIGN KEY (collective_id, booker_partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT schedule_agent_relationship_policies_unique
    UNIQUE (collective_id, bookee_partner_id, booker_partner_id)
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS schedule_agent_relationship_policies;
ALTER TABLE schedule_events DROP CONSTRAINT IF EXISTS schedule_events_event_type_check;
ALTER TABLE schedule_events ADD CONSTRAINT schedule_events_event_type_check
  CHECK (event_type IN ('hold', 'confirmed', 'declined', 'cancelled'));
DROP TABLE IF EXISTS booking_messages;
ALTER TABLE bookings
  DROP COLUMN IF EXISTS confirmed_by_agent_id,
  DROP COLUMN IF EXISTS escalated_to_human;
ALTER TABLE schedule_settings
  DROP COLUMN IF EXISTS agent_id;
ALTER TABLE agents
  DROP COLUMN IF EXISTS schedule_grant;
-- +goose StatementEnd
