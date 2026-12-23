-- +goose Up
-- Tickets domain — Track spine schema (ADR-0066, slice 4).
--
-- Introduces the ticket as the Track domain's primary entity, mirroring the
-- Discussion domain's spine-and-adapter pattern. Tickets are collective-scoped
-- and project-scoped; each ticket carries its own outbox event chain.
--
-- New tables:
--   tickets          — Track domain spine (the ticket entity itself)
--   ticket_comments  — one comment per row, partner or agent authored
--   ticket_labels    — denormalised label projection per ADR-0066 §2.6
--   task_bindings    — symmetric counterpart to discussion_bindings; binds a
--                      ticket to an external issue tracker (GitHub Issues, etc.)

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS tickets (
  id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID        NOT NULL REFERENCES collectives(id),
  project_id      UUID        NOT NULL REFERENCES projects(id),
  title           TEXT        NOT NULL,
  body            TEXT        NOT NULL DEFAULT '',
  status          TEXT        NOT NULL DEFAULT 'open'
                  CHECK (status IN ('open', 'in_progress', 'closed')),
  external_status TEXT,                                -- adapter raw status e.g. "wontfix"
  attributes      JSONB,                               -- adapter-specific bag (ADR-0066 §2.6)
  created_by      UUID        NOT NULL REFERENCES partners(id),
  outbox_id       UUID        NOT NULL,                -- the ticket.created outbox event
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at      TIMESTAMPTZ NOT NULL DEFAULT now()
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_tickets_collective_project_status
  ON tickets (collective_id, project_id, status, updated_at DESC);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS ticket_comments (
  id              UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id   UUID        NOT NULL REFERENCES collectives(id),
  ticket_id       UUID        NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
  author_partner  UUID        REFERENCES partners(id),
  author_agent    UUID        REFERENCES agents(id),
  body            TEXT        NOT NULL,
  deleted_at      TIMESTAMPTZ,                         -- nullable tombstone
  deleted_by      UUID        REFERENCES partners(id),
  outbox_id       UUID        NOT NULL,
  created_at      TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT ticket_comments_one_author CHECK (
    (CASE WHEN author_partner IS NOT NULL THEN 1 ELSE 0 END
   + CASE WHEN author_agent   IS NOT NULL THEN 1 ELSE 0 END) = 1
  )
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_ticket_comments_ticket
  ON ticket_comments (ticket_id, created_at);
-- +goose StatementEnd

-- +goose StatementBegin
-- ticket_labels: denormalised projection of Metadata.Labels per ADR-0066 §2.6.
-- Rebuilt on every write; authoritative copy lives on the ticket row (attributes).
CREATE TABLE IF NOT EXISTS ticket_labels (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  ticket_id     UUID        NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
  label         TEXT        NOT NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (ticket_id, label)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_ticket_labels_ticket
  ON ticket_labels (ticket_id);
CREATE INDEX IF NOT EXISTS idx_ticket_labels_collective_label
  ON ticket_labels (collective_id, label);
-- +goose StatementEnd

-- +goose StatementBegin
-- task_bindings: symmetric counterpart to discussion_bindings.
-- Binds a ticket to an external issue tracker reference (GitHub Issues, Jira, etc.).
-- UNIQUE (ticket_id, adapter_type) ensures at most one binding per adapter per ticket.
CREATE TABLE IF NOT EXISTS task_bindings (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id UUID        NOT NULL REFERENCES collectives(id),
  ticket_id     UUID        NOT NULL REFERENCES tickets(id) ON DELETE CASCADE,
  adapter_type  TEXT        NOT NULL,   -- "github_issues" | "jira" | …
  external_ref  TEXT        NOT NULL,   -- adapter-meaningful id (issue number, key, …)
  is_primary    BOOLEAN     NOT NULL DEFAULT false,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (ticket_id, adapter_type)
);
-- +goose StatementEnd

-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_task_bindings_ticket
  ON task_bindings (ticket_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS task_bindings;
DROP TABLE IF EXISTS ticket_labels;
DROP TABLE IF EXISTS ticket_comments;
DROP TABLE IF EXISTS tickets;
-- +goose StatementEnd
