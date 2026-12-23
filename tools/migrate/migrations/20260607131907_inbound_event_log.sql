-- +goose Up
-- Inbound event log (ADR-0097 §inbound reprocessing): the VERIFIED raw
-- payload of every inbound webhook, one adapter-agnostic table — replay,
-- backfill, and repair insurance. New adapters are just a new adapter_type
-- value, never a new table. Gateway writes are best-effort and toggled by
-- INBOUND_EVENT_LOG (default on). Retention: none yet — a logger sweep in
-- the ADR-0090 pattern owns that when volume warrants.
CREATE TABLE inbound_event_log (
    id            uuid PRIMARY KEY DEFAULT gen_random_uuid(),
    collective_id uuid NOT NULL,
    adapter_type  text NOT NULL,
    delivery_id   text,
    payload       jsonb NOT NULL,
    received_at   timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX inbound_event_log_lookup
    ON inbound_event_log (collective_id, adapter_type, received_at);

-- +goose Down
DROP TABLE inbound_event_log;
