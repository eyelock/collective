-- +goose Up
-- Integration adapters — spine-and-adapter schema foundation (ADR-0066).
--
-- Adds the audit columns and binding / labelling tables that the spine-and-adapter
-- pattern requires. No behaviour change yet; these are the schema prerequisites
-- for the Slack consolidation (slice 1) and Discussion contract (slice 2).
--
-- Changes to discussion_messages:
--   body_kind       — discriminates "full" (Forum native) from "snippet" (external stub)
--   prev_message_id — edit audit chain: non-destructive edit appends a new row here
--   deleted_at/by   — tombstone: delete marks, never removes
--   author_external — raw external identity for unmapped authors (ADR-0066 §2.7)
--   author_status   — "mapped" | "unmapped"
--   attributes      — adapter-specific JSONB bag (Jira priority, Slack pinned, …)
-- The one_author constraint is relaxed to allow unmapped-external messages.
--
-- New tables:
--   discussion_bindings   — replaces inline forums.slack_channel_id (kept as shim for slice 1)
--   discussion_labels     — denormalised label projection for filter / search
--   adapter_outbound_log  — echo-suppression dedup window (ADR-0066 §2.8)

-- +goose StatementBegin
ALTER TABLE discussion_messages
  ADD COLUMN IF NOT EXISTS body_kind       TEXT        NOT NULL DEFAULT 'full'
      CHECK (body_kind IN ('full', 'snippet')),
  ADD COLUMN IF NOT EXISTS prev_message_id UUID        REFERENCES discussion_messages(id),
  ADD COLUMN IF NOT EXISTS deleted_at      TIMESTAMPTZ,
  ADD COLUMN IF NOT EXISTS deleted_by      UUID        REFERENCES partners(id),
  ADD COLUMN IF NOT EXISTS author_external TEXT,
  ADD COLUMN IF NOT EXISTS author_status   TEXT        NOT NULL DEFAULT 'mapped'
      CHECK (author_status IN ('mapped', 'unmapped')),
  ADD COLUMN IF NOT EXISTS attributes      JSONB;
-- +goose StatementEnd

-- +goose StatementBegin
-- Relax the one_author constraint to permit unmapped-external messages
-- (both author_partner and author_agent are NULL; author_external is set).
ALTER TABLE discussion_messages
  DROP CONSTRAINT IF EXISTS discussion_messages_one_author;

ALTER TABLE discussion_messages
  ADD CONSTRAINT discussion_messages_one_author CHECK (
    -- at most one of partner/agent
    (CASE WHEN author_partner   IS NOT NULL THEN 1 ELSE 0 END
   + CASE WHEN author_agent     IS NOT NULL THEN 1 ELSE 0 END) <= 1
    -- and at least one author source is present
    AND (author_partner IS NOT NULL
      OR author_agent   IS NOT NULL
      OR author_external IS NOT NULL)
  );
-- +goose StatementEnd

-- +goose StatementBegin
-- discussion_bindings: replaces inline forums.slack_channel_id (scope_type='forum')
-- and discussions.slack_thread_ts (scope_type='discussion').
-- The legacy columns are kept as back-compat shims for slice 1; removed in slice 2.
CREATE TABLE IF NOT EXISTS discussion_bindings (
  id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID         NOT NULL REFERENCES collectives(id),
  scope_type    TEXT         NOT NULL CHECK (scope_type IN ('forum', 'discussion')),
  scope_id      UUID         NOT NULL,     -- forums.id or discussions.id
  adapter_type  TEXT         NOT NULL,     -- "slack" | "email" | "forum"
  external_ref  TEXT         NOT NULL,     -- adapter-meaningful id (channel_id, thread_ts, …)
  is_primary    BOOLEAN      NOT NULL DEFAULT false,
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (scope_type, scope_id, adapter_type)
);

CREATE INDEX IF NOT EXISTS idx_discussion_bindings_scope
  ON discussion_bindings (scope_type, scope_id);
-- +goose StatementEnd

-- +goose StatementBegin
-- discussion_labels: denormalised projection of Metadata.Labels.
-- Rebuilt on every write; authoritative copy is in the message/discussion row.
CREATE TABLE IF NOT EXISTS discussion_labels (
  id            UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID         NOT NULL REFERENCES collectives(id),
  discussion_id UUID         NOT NULL REFERENCES discussions(id) ON DELETE CASCADE,
  label         TEXT         NOT NULL,
  created_at    TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (discussion_id, label)
);

CREATE INDEX IF NOT EXISTS idx_discussion_labels_discussion
  ON discussion_labels (discussion_id);
CREATE INDEX IF NOT EXISTS idx_discussion_labels_collective_label
  ON discussion_labels (collective_id, label);
-- +goose StatementEnd

-- +goose StatementBegin
-- adapter_outbound_log: echo-suppression dedup window (ADR-0066 §2.8).
-- The adapter records (external_ref, spine_message_id) at send time.
-- The ingress checks this table on every inbound event; a hit within the
-- dedup window (default 10 minutes) is dropped silently.
CREATE TABLE IF NOT EXISTS adapter_outbound_log (
  id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id    UUID         NOT NULL REFERENCES collectives(id),
  adapter_type     TEXT         NOT NULL,
  external_ref     TEXT         NOT NULL,    -- composite: thread_ref + ":" + message_ref
  spine_message_id UUID         NOT NULL REFERENCES discussion_messages(id),
  posted_at        TIMESTAMPTZ  NOT NULL DEFAULT now()
);

CREATE INDEX IF NOT EXISTS idx_adapter_outbound_log_dedup
  ON adapter_outbound_log (adapter_type, external_ref, posted_at DESC);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS adapter_outbound_log;
DROP TABLE IF EXISTS discussion_labels;
DROP TABLE IF EXISTS discussion_bindings;
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE discussion_messages
  DROP CONSTRAINT IF EXISTS discussion_messages_one_author;

ALTER TABLE discussion_messages
  ADD CONSTRAINT discussion_messages_one_author
    CHECK ((author_partner IS NOT NULL) <> (author_agent IS NOT NULL));
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE discussion_messages
  DROP COLUMN IF EXISTS attributes,
  DROP COLUMN IF EXISTS author_status,
  DROP COLUMN IF EXISTS author_external,
  DROP COLUMN IF EXISTS deleted_by,
  DROP COLUMN IF EXISTS deleted_at,
  DROP COLUMN IF EXISTS prev_message_id,
  DROP COLUMN IF EXISTS body_kind;
-- +goose StatementEnd
