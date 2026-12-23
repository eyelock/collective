-- +goose Up
-- Schedule spine S1 (ADR-0162, fourth ADR-0066 spine after Discuss/Tasks/Store).
-- Creates every spine table up front so S2-S5 are additive-only:
--   availability_windows      — weekly windows a partner authors, IANA-tz anchored
--   availability_exceptions   — dated one-off blocks/opens
--   bookings                  — the booking spine record, hold->confirmed lifecycle
--   external_busy_intervals   — adapter-written flattened busy data (S4; empty here)
--   schedule_bindings         — ADR-0066 standard binding anatomy (mirrors task_bindings)
--   schedule_feed_tokens      — outbound iCal feed tokens (S3; empty here)
--   schedule_settings         — per-partner slot duration + confirmation dial notch
--
-- OQ1 (epic #494): discrete slots, grid enforced at request-validation time, NOT
-- in the schema — bookings store plain starts_at/ends_at TIMESTAMPTZ.
-- OQ6: no capacity column — one booker_partner_id per booking.
-- OQ3: lifecycle hold -> confirmed | declined | expired | cancelled, cancel-only v1.

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS availability_windows (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  partner_id    UUID        NOT NULL,
  -- 0=Sunday .. 6=Saturday (matches Go time.Weekday), so slot computation never
  -- has to translate between two weekday conventions.
  weekday       SMALLINT    NOT NULL CHECK (weekday BETWEEN 0 AND 6),
  start_time    TIME        NOT NULL,
  end_time      TIME        NOT NULL CHECK (end_time > start_time),
  -- Never a UTC offset — DST must follow the person (ADR-0162 §5).
  timezone      TEXT        NOT NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT availability_windows_partner_fkey
    FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_availability_windows_partner
  ON availability_windows (collective_id, partner_id, weekday);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS availability_exceptions (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  partner_id    UUID        NOT NULL,
  start_date    DATE        NOT NULL,
  end_date      DATE        NOT NULL CHECK (end_date >= start_date),
  -- 'block' removes otherwise-open time ("out 14-18 Sep"); 'open' adds bookable
  -- time outside the weekly windows ("extra Saturday on the 20th").
  kind          TEXT        NOT NULL CHECK (kind IN ('block', 'open')),
  note          TEXT,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT availability_exceptions_partner_fkey
    FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_availability_exceptions_partner
  ON availability_exceptions (collective_id, partner_id, start_date, end_date);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS schedule_settings (
  id                     UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id          UUID        NOT NULL REFERENCES collectives(id),
  partner_id             UUID        NOT NULL,
  slot_duration_minutes  INT         NOT NULL DEFAULT 30 CHECK (slot_duration_minutes > 0),
  -- Confirmation dial (ADR-0162 §2). Only 'human' is a working path in S1 — the
  -- column exists so the setting has a stable home, but 'agent'/'auto' are inert
  -- until S4/S5 land the notches that act on them.
  confirmation_mode      TEXT        NOT NULL DEFAULT 'human'
                         CHECK (confirmation_mode IN ('human', 'agent', 'auto')),
  created_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at             TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT schedule_settings_partner_fkey
    FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE,
  UNIQUE (collective_id, partner_id)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS bookings (
  id                UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID        NOT NULL REFERENCES collectives(id),
  booker_partner_id UUID        NOT NULL,
  bookee_partner_id UUID        NOT NULL,
  starts_at         TIMESTAMPTZ NOT NULL,
  ends_at           TIMESTAMPTZ NOT NULL CHECK (ends_at > starts_at),
  status            TEXT        NOT NULL DEFAULT 'hold'
                     CHECK (status IN ('hold', 'confirmed', 'declined', 'expired', 'cancelled')),
  -- Required, multi-line markdown — the thing the bookee decides on when the
  -- hold lands in their inbox (ADR-0162 §3, house rule: never single-line).
  purpose           TEXT        NOT NULL CHECK (btrim(purpose) <> ''),
  -- Optional polymorphic collaboration link (ADR-0073 paired-null CHECK, same
  -- shape as tickets.source_kind/source_id).
  source_kind       TEXT        CHECK (source_kind IS NULL OR source_kind IN ('review', 'consultancy', 'discussion')),
  source_id         UUID,
  outbox_id         UUID        NOT NULL,
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT bookings_source_pair CHECK ((source_kind IS NULL) = (source_id IS NULL)),
  CONSTRAINT bookings_booker_fkey
    FOREIGN KEY (collective_id, booker_partner_id) REFERENCES partners (collective_id, id),
  CONSTRAINT bookings_bookee_fkey
    FOREIGN KEY (collective_id, bookee_partner_id) REFERENCES partners (collective_id, id),
  -- Composite-FK tenant-integrity target (ADR-0067) for schedule_bindings below.
  CONSTRAINT bookings_cid_id_key UNIQUE (collective_id, id)
);
-- +goose StatementEnd

-- +goose StatementBegin
-- Bookee-scoped lookup drives both slot computation (existing holds/confirmed
-- bookings to subtract) and the bookee's own booking list.
CREATE INDEX IF NOT EXISTS idx_bookings_bookee
  ON bookings (collective_id, bookee_partner_id, starts_at);
CREATE INDEX IF NOT EXISTS idx_bookings_booker
  ON bookings (collective_id, booker_partner_id, starts_at);
CREATE INDEX IF NOT EXISTS idx_bookings_source
  ON bookings (collective_id, source_kind, source_id)
  WHERE source_kind IS NOT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
-- Adapter-written, horizon-bounded busy data (S4). Replace-on-poll: a poll run
-- deletes and re-inserts a partner+source's rows rather than diffing, so a
-- stale poll can only ever widen or narrow the busy window, never leave
-- orphaned stale intervals behind.
CREATE TABLE IF NOT EXISTS external_busy_intervals (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  partner_id    UUID        NOT NULL,
  source        TEXT        NOT NULL,    -- adapter identifier, e.g. "ical:<integration_id>"
  starts_at     TIMESTAMPTZ NOT NULL,
  ends_at       TIMESTAMPTZ NOT NULL CHECK (ends_at > starts_at),
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT external_busy_intervals_partner_fkey
    FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_external_busy_intervals_partner
  ON external_busy_intervals (collective_id, partner_id, starts_at);
-- +goose StatementEnd

-- +goose StatementBegin
-- schedule_bindings: ADR-0066 standard binding anatomy, symmetric to
-- task_bindings — binds a booking to an external calendar event reference
-- (used by S3/S4's ICS sync; no adapter writes this yet).
CREATE TABLE IF NOT EXISTS schedule_bindings (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  booking_id    UUID        NOT NULL,
  adapter_type  TEXT        NOT NULL,   -- "ical" | "caldav" | …
  external_ref  TEXT        NOT NULL,   -- adapter-meaningful event id/UID
  is_primary    BOOLEAN     NOT NULL DEFAULT false,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT schedule_bindings_booking_fkey
    FOREIGN KEY (collective_id, booking_id) REFERENCES bookings (collective_id, id) ON DELETE CASCADE,
  UNIQUE (booking_id, adapter_type)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_schedule_bindings_booking
  ON schedule_bindings (booking_id);
-- +goose StatementEnd

-- +goose StatementBegin
-- Outbound iCal feed tokens (S3). Self-serve rotate; rotation revokes the old
-- token immediately (OQ5) rather than allowing a grace overlap — a stale
-- subscription simply starts 404ing, same as a revoked API key.
CREATE TABLE IF NOT EXISTS schedule_feed_tokens (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  partner_id    UUID        NOT NULL,
  token_hash    TEXT        NOT NULL UNIQUE,   -- sha256 of the raw feed token
  active        BOOLEAN     NOT NULL DEFAULT true,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  rotated_at    TIMESTAMPTZ,
  CONSTRAINT schedule_feed_tokens_partner_fkey
    FOREIGN KEY (collective_id, partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_schedule_feed_tokens_partner
  ON schedule_feed_tokens (collective_id, partner_id) WHERE active;
-- +goose StatementEnd

-- +goose StatementBegin
-- Notification feed (gateway-written in the booking tx; notifier drains —
-- same shape as discussion_message_events). The recipient is computed at
-- write time because only the acting handler knows who the counterparty is
-- (e.g. cancel notifies whichever party did NOT cancel). Loose FKs by design.
CREATE TABLE IF NOT EXISTS schedule_events (
  id                   UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id        UUID         NOT NULL REFERENCES collectives(id),
  booking_id           UUID         NOT NULL,                    -- notification subject_id
  event_type           TEXT         NOT NULL CHECK (event_type IN ('hold', 'confirmed', 'declined', 'cancelled')),
  recipient_partner_id UUID         NOT NULL,
  preview              TEXT         NOT NULL DEFAULT '',
  recorded_at          TIMESTAMPTZ  NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_schedule_events_recorded
  ON schedule_events (recorded_at);
-- +goose StatementEnd

-- Coarse permission layer (ADR-0162 §7), combined with anchor-decides
-- fine-grained checks on individual bookings (schedule_authz.go).
-- +goose StatementBegin
INSERT INTO permissions (slug, description) VALUES
  ('schedule:read',   'View another partner''s bookable slots and bookings'),
  ('schedule:book',   'Create a booking hold against another partner''s availability'),
  ('schedule:manage', 'Manage another partner''s availability windows and exceptions')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- Every partner may read slots, book, and manage their OWN availability by
-- identity alone (anchor-decides, mirroring the standalone-task precedent in
-- ticket_authz.go — "needs nothing beyond authentication"). These coarse
-- slugs back the collective.admin OVERRIDE path only (act on someone else's
-- schedule), mirroring integration:manage's grant shape.
-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND p.slug IN ('schedule:read', 'schedule:book', 'schedule:manage')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM permissions WHERE slug IN ('schedule:read', 'schedule:book', 'schedule:manage');
DROP TABLE IF EXISTS schedule_events;
DROP TABLE IF EXISTS schedule_feed_tokens;
DROP TABLE IF EXISTS schedule_bindings;
DROP TABLE IF EXISTS external_busy_intervals;
DROP TABLE IF EXISTS bookings;
DROP TABLE IF EXISTS schedule_settings;
DROP TABLE IF EXISTS availability_exceptions;
DROP TABLE IF EXISTS availability_windows;
-- +goose StatementEnd
