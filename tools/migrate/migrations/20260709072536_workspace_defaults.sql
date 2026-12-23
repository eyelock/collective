-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0170 candidate backlog — workspace defaults (#568).
--
-- timezone is free-form (validated as an IANA zone name at the application
-- layer, not the database — Postgres has no built-in IANA-zone-name check
-- constraint short of pg_timezone_names, which is a system view rather than
-- a domain we can CHECK against); NULL means "unset", matching every other
-- optional workspace column in this table. default_engagement_level uses the
-- same four /v1/interact engagement levels enforced elsewhere in the
-- codebase (collective-dev skill) — 'consultancy' is deliberately excluded,
-- since it is not a valid engagement_level value; it is reached only via a
-- depth-transition out of 'review' (ADR-0044/0030), never set directly.
-- Defaults to 'assistant' (the same default /v1/interact itself falls back
-- to when a caller omits engagement_level) so an unconfigured workspace
-- behaves exactly as it does today.
------------------------------------------------------------------------------
ALTER TABLE workspaces
  ADD COLUMN IF NOT EXISTS timezone TEXT,
  ADD COLUMN IF NOT EXISTS default_engagement_level TEXT NOT NULL DEFAULT 'assistant'
    CHECK (default_engagement_level IN ('assistant', 'probe', 'question', 'review'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE workspaces
  DROP COLUMN IF EXISTS timezone,
  DROP COLUMN IF EXISTS default_engagement_level;
-- +goose StatementEnd
