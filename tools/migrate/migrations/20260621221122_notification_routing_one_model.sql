-- ADR-0122 — Notification delivery is one model.
--
-- notifications gains a polymorphic recipient (recipient_kind + recipient_id)
-- replacing the hard recipient_partner. The `channels` table — which conflated
-- "reach me here" (outbound) with "recognise me as this" (inbound) — splits into
-- delivery_routes and identity_links, each collective-scoped and each carrying
-- the carrier integration explicitly. The legacy `web` channel-type is dropped:
-- the in-app bell IS the notifications table, never a route.
--
-- Migration posture (ADR-0122 "Migration & deploy posture"): clean replace,
-- fix-forward-only. This relaxes one-version-back-compat for this slice — the
-- previous image will 500 on notification inserts against the migrated schema,
-- so deploy this release standalone. A working down() is still provided for
-- migration reversibility (prove `make migrate up` AND `down`).

-- +goose Up

------------------------------------------------------------------------------
-- notifications: polymorphic recipient
------------------------------------------------------------------------------

-- The polymorphic recipient is a logical FK into partners/collectives/… — no
-- single-table FK can express it, so the composite recipient_partner FK goes.
ALTER TABLE notifications DROP CONSTRAINT notifications_recipient_partner_fkey;

ALTER TABLE notifications
  ADD COLUMN recipient_kind TEXT NOT NULL DEFAULT 'partner'
    CHECK (recipient_kind IN ('partner','collective')),
  ADD COLUMN recipient_id UUID;

UPDATE notifications SET recipient_id = recipient_partner;

ALTER TABLE notifications ALTER COLUMN recipient_id SET NOT NULL;

-- Repoint the MCP NOTIFY trigger off recipient_partner. The MCP resource feed is
-- partner-addressed, so only partner-kind rows notify (collective rows are
-- schema headroom this slice and have no MCP subscriber).
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mcp_notify_notification_insert()
RETURNS TRIGGER AS $$
BEGIN
  IF NEW.recipient_kind = 'partner' THEN
    PERFORM pg_notify(
      'mcp_resource_updated',
      json_build_object(
        'type',       'notification',
        'partner_id', NEW.recipient_id
      )::text
    );
  END IF;
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

DROP INDEX uniq_notifications;
DROP INDEX idx_notifications_unseen;

ALTER TABLE notifications DROP COLUMN recipient_partner;

CREATE UNIQUE INDEX uniq_notifications
  ON notifications (recipient_kind, recipient_id, notification_type, subject_id);

CREATE INDEX idx_notifications_unseen
  ON notifications (recipient_kind, recipient_id, created_at DESC)
  WHERE seen_at IS NULL;

------------------------------------------------------------------------------
-- channels split: delivery_routes (outbound) + identity_links (inbound)
------------------------------------------------------------------------------

-- A delivery route: reach recipient (kind,id) over `adapter` via the carrier
-- `integration_id`, at `address`. integration_id NULL = no carrier yet (the row
-- is unsendable and carried as disabled). adapter is an open set (no CHECK).
CREATE TABLE delivery_routes (
  id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID         NOT NULL REFERENCES collectives(id),
  recipient_kind TEXT         NOT NULL DEFAULT 'partner'
                              CHECK (recipient_kind IN ('partner','collective')),
  recipient_id   UUID         NOT NULL,
  adapter        TEXT         NOT NULL,
  integration_id UUID         REFERENCES integrations(id),
  address        TEXT         NOT NULL,
  enabled        BOOLEAN      NOT NULL DEFAULT true,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, recipient_kind, recipient_id, adapter, address)
);

CREATE INDEX idx_delivery_routes_recipient
  ON delivery_routes (collective_id, recipient_kind, recipient_id)
  WHERE enabled = true;

-- An identity link: inbound mail/posts on `adapter` from `address` are
-- recognised as recipient (kind,id). No carrier — inbound needs no creds.
-- One address maps to at most one recipient per (collective, adapter).
CREATE TABLE identity_links (
  id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID         NOT NULL REFERENCES collectives(id),
  recipient_kind TEXT         NOT NULL DEFAULT 'partner'
                              CHECK (recipient_kind IN ('partner','collective')),
  recipient_id   UUID         NOT NULL,
  adapter        TEXT         NOT NULL,
  address        TEXT         NOT NULL,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, adapter, address)
);

CREATE INDEX idx_identity_links_recipient
  ON identity_links (collective_id, recipient_kind, recipient_id);

-- Backfill outbound routes from channels. Reuse channels.id as the route id so
-- existing channel_deliveries.channel_id rows stay valid when repointed below.
--   email → carrier = the collective's designated email sender (at most one);
--           enabled only if a sender exists (else needs-carrier, disabled).
--   slack → no carrier is inferable once the global SLACK_BOT_TOKEN is gone, so
--           migrate disabled — the partner re-enrols against their Slack
--           integration (ADR-0122 backfill; cost ~0 for the founding cohort).
-- web/github are not delivery routes (web = the bell; github = identity-only).
INSERT INTO delivery_routes (id, collective_id, recipient_kind, recipient_id, adapter, integration_id, address, enabled)
SELECT
  c.id,
  c.collective_id,
  'partner',
  c.partner_id,
  c.channel_type,
  CASE WHEN c.channel_type = 'email' THEN (
    SELECT i.id FROM integrations i
    WHERE i.collective_id = c.collective_id
      AND i.adapter_type = 'email'
      AND i.owner_scope = 'collective'
      AND i.meta->>'is_notification_sender' = 'true'
    LIMIT 1
  ) END,
  c.address,
  CASE WHEN c.channel_type = 'email' THEN c.enabled AND EXISTS (
    SELECT 1 FROM integrations i
    WHERE i.collective_id = c.collective_id
      AND i.adapter_type = 'email'
      AND i.owner_scope = 'collective'
      AND i.meta->>'is_notification_sender' = 'true'
  ) ELSE false END
FROM channels c
WHERE c.channel_type IN ('email','slack');

-- Backfill inbound identities for every address that doubles as one (email,
-- slack, github). web is neither outbound nor inbound, so it disappears.
INSERT INTO identity_links (collective_id, recipient_kind, recipient_id, adapter, address)
SELECT c.collective_id, 'partner', c.partner_id, c.channel_type, c.address
FROM channels c
WHERE c.channel_type IN ('email','slack','github')
ON CONFLICT (collective_id, adapter, address) DO NOTHING;

-- Drop deliveries to channels that have no successor route (web bell no-ops,
-- github identity-only) before repointing the FK.
DELETE FROM channel_deliveries cd
USING channels c
WHERE cd.channel_id = c.id AND c.channel_type IN ('web','github');

ALTER TABLE channel_deliveries DROP CONSTRAINT channel_deliveries_channel_id_fkey;
ALTER TABLE channel_deliveries RENAME COLUMN channel_id TO route_id;
ALTER TABLE channel_deliveries
  RENAME CONSTRAINT channel_deliveries_notification_id_channel_id_key
                 TO channel_deliveries_notification_id_route_id_key;
ALTER TABLE channel_deliveries
  ADD CONSTRAINT channel_deliveries_route_id_fkey
  FOREIGN KEY (route_id) REFERENCES delivery_routes(id) ON DELETE CASCADE;

DROP TABLE channels;

-- Open the inbound adapter set: a new adapter needs no schema change.
ALTER TABLE inbound_messages DROP CONSTRAINT inbound_messages_source_check;

-- +goose Down

------------------------------------------------------------------------------
-- channels: reconstitute from delivery_routes + identity_links
------------------------------------------------------------------------------

ALTER TABLE inbound_messages
  ADD CONSTRAINT inbound_messages_source_check CHECK (source IN ('email','slack'));

CREATE TABLE channels (
  id             UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID         NOT NULL REFERENCES collectives(id),
  partner_id     UUID         NOT NULL,
  channel_type   TEXT         NOT NULL CHECK (channel_type IN ('email','slack','web','github')),
  address        TEXT         NOT NULL,
  enabled        BOOLEAN      NOT NULL DEFAULT true,
  created_at     TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (collective_id, partner_id, channel_type, address)
);
ALTER TABLE channels ADD CONSTRAINT channels_partner_id_fkey
  FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id);

CREATE INDEX idx_channels_partner_enabled
  ON channels (collective_id, partner_id) WHERE enabled = true;

-- Routes restore as channels, reusing the id so channel_deliveries stays valid.
INSERT INTO channels (id, collective_id, partner_id, channel_type, address, enabled)
SELECT id, collective_id, recipient_id, adapter, address, enabled
FROM delivery_routes
WHERE recipient_kind = 'partner';

-- Identity-only addresses (github, and any inbound address with no route) become
-- channels too; collisions with a route-derived row keep the route's id.
INSERT INTO channels (collective_id, partner_id, channel_type, address, enabled)
SELECT collective_id, recipient_id, adapter, address, true
FROM identity_links
WHERE recipient_kind = 'partner'
ON CONFLICT (collective_id, partner_id, channel_type, address) DO NOTHING;

ALTER TABLE channel_deliveries DROP CONSTRAINT channel_deliveries_route_id_fkey;
ALTER TABLE channel_deliveries RENAME COLUMN route_id TO channel_id;
ALTER TABLE channel_deliveries
  RENAME CONSTRAINT channel_deliveries_notification_id_route_id_key
                 TO channel_deliveries_notification_id_channel_id_key;
ALTER TABLE channel_deliveries
  ADD CONSTRAINT channel_deliveries_channel_id_fkey
  FOREIGN KEY (channel_id) REFERENCES channels(id) ON DELETE CASCADE;

DROP TABLE delivery_routes;
DROP TABLE identity_links;

------------------------------------------------------------------------------
-- notifications: restore recipient_partner
------------------------------------------------------------------------------

ALTER TABLE notifications ADD COLUMN recipient_partner UUID;
UPDATE notifications SET recipient_partner = recipient_id WHERE recipient_kind = 'partner';
ALTER TABLE notifications ALTER COLUMN recipient_partner SET NOT NULL;

DROP INDEX uniq_notifications;
DROP INDEX idx_notifications_unseen;

ALTER TABLE notifications DROP COLUMN recipient_kind;
ALTER TABLE notifications DROP COLUMN recipient_id;

CREATE UNIQUE INDEX uniq_notifications
  ON notifications (recipient_partner, notification_type, subject_id);
CREATE INDEX idx_notifications_unseen
  ON notifications (recipient_partner, created_at DESC)
  WHERE seen_at IS NULL;

ALTER TABLE notifications ADD CONSTRAINT notifications_recipient_partner_fkey
  FOREIGN KEY (collective_id, recipient_partner) REFERENCES partners (collective_id, id);

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mcp_notify_notification_insert()
RETURNS TRIGGER AS $$
BEGIN
  PERFORM pg_notify(
    'mcp_resource_updated',
    json_build_object(
      'type',       'notification',
      'partner_id', NEW.recipient_partner
    )::text
  );
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd
