-- +goose Up
-- ADR-0180: separate Credentials from the spine bindings that use them. A
-- credential's `kind` names the external system it authenticates to; today's
-- adapter_type (still load-bearing at 9+ call sites — inbound webhook secret
-- resolution, container-list dispatch, schedule poll `source` strings) stays
-- untouched. `enabled_spines` is the user-narrowable subset of what the kind
-- can back — a fine-grained GitHub token may carry Discuss+Store grants but
-- not Tasks, so the row records exactly what was granted, not what's possible.

-- +goose StatementBegin
ALTER TABLE integrations ADD COLUMN kind TEXT;
-- +goose StatementEnd

-- +goose StatementBegin
UPDATE integrations SET kind = CASE adapter_type
  WHEN 'github-issues'      THEN 'github'
  WHEN 'github-discussions' THEN 'github'
  WHEN 'github-repo'        THEN 'github'
  ELSE adapter_type
END;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ALTER COLUMN kind SET NOT NULL;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ADD CONSTRAINT integrations_kind_check CHECK (
  kind IN ('slack','github','jira','s3','email','ical','caldav','anthropic','openai')
);
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ADD COLUMN enabled_spines TEXT[] NOT NULL DEFAULT '{}';
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations ADD CONSTRAINT integrations_enabled_spines_check CHECK (
  enabled_spines <@ ARRAY['discuss','tasks','store','schedule']::text[]
);
-- +goose StatementEnd

-- Backfill: every existing row keeps EXACTLY the capability it was created
-- for — no row silently widens. email (notification carrier) and
-- anthropic/openai (BYOK LLM keys, ADR-0119) are not spine-backing, so they
-- get the empty set.
-- +goose StatementBegin
UPDATE integrations SET enabled_spines = CASE adapter_type
  WHEN 'slack'              THEN ARRAY['discuss']
  WHEN 'github-discussions' THEN ARRAY['discuss']
  WHEN 'github-issues'      THEN ARRAY['tasks']
  WHEN 'jira'               THEN ARRAY['tasks']
  WHEN 'github-repo'        THEN ARRAY['store']
  WHEN 's3'                 THEN ARRAY['store']
  WHEN 'ical'               THEN ARRAY['schedule']
  WHEN 'caldav'             THEN ARRAY['schedule']
  ELSE ARRAY[]::text[]
END::text[];
-- +goose StatementEnd

-- Filter index for the per-spine credential pickers (WHERE kind = $1 AND
-- enabled_spines @> ARRAY[$2]).
-- +goose StatementBegin
CREATE INDEX idx_integrations_enabled_spines ON integrations USING GIN (enabled_spines);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_integrations_enabled_spines;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP CONSTRAINT IF EXISTS integrations_enabled_spines_check;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP COLUMN IF EXISTS enabled_spines;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP CONSTRAINT IF EXISTS integrations_kind_check;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE integrations DROP COLUMN IF EXISTS kind;
-- +goose StatementEnd
