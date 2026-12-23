-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0167 — Concierge knows the user (S1).
--
-- Distinct from contractor_profiles: that table is the marketplace-facing
-- bio/availability/skills/contact a Partner shows to others. This one is
-- "how the Concierge should treat me" — a custom system-prompt override
-- (falls back to contractor_profiles.bio when unset) plus the Partner's
-- own tunable TTL for the my_context live-context cache.
------------------------------------------------------------------------------
CREATE TABLE IF NOT EXISTS concierge_settings (
  partner_id                UUID        PRIMARY KEY REFERENCES partners(id) ON DELETE CASCADE,
  system_prompt             TEXT        NOT NULL DEFAULT '',
  context_cache_ttl_seconds INT         NOT NULL DEFAULT 600,
  updated_at                TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS concierge_settings;
-- +goose StatementEnd
