-- ADR-0067 tenant integrity for the six FKs tables added after the May
-- tenant-net migration (20260529123242) reintroduced as single-column (#931).
--
-- Each becomes the composite
--   FOREIGN KEY (collective_id, col) REFERENCES parent (collective_id, id)
-- so the database itself refuses a cross-tenant reference. ON DELETE actions
-- are preserved; every child collective_id is NOT NULL, so the SET NULL ones
-- name their column (Postgres 15+), or a parent delete would null
-- collective_id too and fail (#528). partners and agents already carry the
-- UNIQUE (collective_id, id) targets.
--
-- The composite ADD validates existing rows: a pre-existing cross-tenant row
-- fails this migration and goose rolls it back. Run tools/fk-preflight against
-- a database before applying to confirm none exist.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE agent_evals DROP CONSTRAINT agent_evals_run_by_fkey;
ALTER TABLE agent_evals ADD CONSTRAINT agent_evals_run_by_fkey
  FOREIGN KEY (collective_id, run_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (run_by);

ALTER TABLE booking_messages DROP CONSTRAINT booking_messages_agent_id_fkey;
ALTER TABLE booking_messages ADD CONSTRAINT booking_messages_agent_id_fkey
  FOREIGN KEY (collective_id, agent_id) REFERENCES agents (collective_id, id);

ALTER TABLE bookings DROP CONSTRAINT bookings_confirmed_by_agent_id_fkey;
ALTER TABLE bookings ADD CONSTRAINT bookings_confirmed_by_agent_id_fkey
  FOREIGN KEY (collective_id, confirmed_by_agent_id) REFERENCES agents (collective_id, id);

ALTER TABLE data_export_requests DROP CONSTRAINT data_export_requests_partner_id_fkey;
ALTER TABLE data_export_requests ADD CONSTRAINT data_export_requests_partner_id_fkey
  FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id)
  ON DELETE CASCADE;

ALTER TABLE pending_agent_confirmations DROP CONSTRAINT pending_agent_confirmations_requester_partner_fkey;
ALTER TABLE pending_agent_confirmations ADD CONSTRAINT pending_agent_confirmations_requester_partner_fkey
  FOREIGN KEY (collective_id, requester_partner) REFERENCES partners (collective_id, id);

ALTER TABLE schedule_settings DROP CONSTRAINT schedule_settings_agent_id_fkey;
ALTER TABLE schedule_settings ADD CONSTRAINT schedule_settings_agent_id_fkey
  FOREIGN KEY (collective_id, agent_id) REFERENCES agents (collective_id, id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE schedule_settings DROP CONSTRAINT schedule_settings_agent_id_fkey;
ALTER TABLE schedule_settings ADD CONSTRAINT schedule_settings_agent_id_fkey
  FOREIGN KEY (agent_id) REFERENCES agents (id);

ALTER TABLE pending_agent_confirmations DROP CONSTRAINT pending_agent_confirmations_requester_partner_fkey;
ALTER TABLE pending_agent_confirmations ADD CONSTRAINT pending_agent_confirmations_requester_partner_fkey
  FOREIGN KEY (requester_partner) REFERENCES partners (id);

ALTER TABLE data_export_requests DROP CONSTRAINT data_export_requests_partner_id_fkey;
ALTER TABLE data_export_requests ADD CONSTRAINT data_export_requests_partner_id_fkey
  FOREIGN KEY (partner_id) REFERENCES partners (id) ON DELETE CASCADE;

ALTER TABLE bookings DROP CONSTRAINT bookings_confirmed_by_agent_id_fkey;
ALTER TABLE bookings ADD CONSTRAINT bookings_confirmed_by_agent_id_fkey
  FOREIGN KEY (confirmed_by_agent_id) REFERENCES agents (id);

ALTER TABLE booking_messages DROP CONSTRAINT booking_messages_agent_id_fkey;
ALTER TABLE booking_messages ADD CONSTRAINT booking_messages_agent_id_fkey
  FOREIGN KEY (agent_id) REFERENCES agents (id);

ALTER TABLE agent_evals DROP CONSTRAINT agent_evals_run_by_fkey;
ALTER TABLE agent_evals ADD CONSTRAINT agent_evals_run_by_fkey
  FOREIGN KEY (run_by) REFERENCES partners (id) ON DELETE SET NULL;
-- +goose StatementEnd
