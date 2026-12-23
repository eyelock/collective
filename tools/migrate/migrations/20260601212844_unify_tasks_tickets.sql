-- +goose Up
-- ADR-0072 — unify tasks & tickets. Collapse project_tasks (registry) into the
-- gateway-owned `tickets` spine so tickets are the single Tasks-domain item.
-- See docs/architecture/adr/0072-unify-tasks-and-tickets.md.
--
-- Lifecycle (Model B): draft = uncommitted quick-capture; ticket = committed.
-- Binding (task_bindings) is a SEPARATE axis that requires lifecycle='ticket'.
-- Every existing row (pre-existing tickets AND migrated project_tasks) is real
-- committed work → lifecycle='ticket'; only NEW quick-capture defaults to draft.

-- 1. New columns. assignee_* mirror project_tasks; lifecycle is the draft→ticket
--    axis; project_id becomes optional so a task can stand alone (no project).
ALTER TABLE tickets
  ADD COLUMN assignee_partner UUID,
  ADD COLUMN assignee_agent   UUID,
  ADD COLUMN lifecycle        TEXT NOT NULL DEFAULT 'draft'
                              CHECK (lifecycle IN ('draft','ticket')),
  ADD CONSTRAINT tickets_one_assignee
    CHECK (assignee_partner IS NULL OR assignee_agent IS NULL);

ALTER TABLE tickets ALTER COLUMN project_id DROP NOT NULL;

-- Composite (collective_id, <col>) FKs to match the tenant-integrity convention
-- applied in 20260529123242. MATCH SIMPLE means a NULL assignee/project simply
-- skips the check — exactly the standalone / unassigned behaviour we want.
ALTER TABLE tickets
  ADD CONSTRAINT tickets_assignee_partner_fkey
    FOREIGN KEY (collective_id, assignee_partner) REFERENCES partners (collective_id, id),
  ADD CONSTRAINT tickets_assignee_agent_fkey
    FOREIGN KEY (collective_id, assignee_agent)   REFERENCES agents (collective_id, id);

-- 2. Reconcile the status vocabulary onto the richer project_tasks set. Remap
--    existing ticket rows BEFORE swapping the CHECK so they stay valid.
ALTER TABLE tickets DROP CONSTRAINT tickets_status_check;
UPDATE tickets SET status = CASE status
    WHEN 'open'   THEN 'todo'
    WHEN 'closed' THEN 'done'
    ELSE status                      -- 'in_progress' carries over unchanged
  END;
ALTER TABLE tickets ALTER COLUMN status SET DEFAULT 'todo';
ALTER TABLE tickets
  ADD CONSTRAINT tickets_status_check
    CHECK (status IN ('todo','in_progress','blocked','done'));

-- 3. Every pre-existing ticket is committed work → lifecycle='ticket'.
--    (DEFAULT 'draft' applies only to NEW quick-capture from here on.)
UPDATE tickets SET lifecycle = 'ticket';

-- 4. Migrate every project_tasks row into tickets as a committed ticket.
--    description→body (COALESCE; body is NOT NULL), created_by_partner→created_by,
--    fresh outbox_id (not an FK — migrated rows have no replayed event).
--    created_by_agent is intentionally dropped: tickets attribute creation to a
--    partner only (minor, acceptable for Ring 0).
INSERT INTO tickets
    (id, collective_id, project_id, title, body, status,
     assignee_partner, assignee_agent, created_by, outbox_id,
     lifecycle, created_at, updated_at)
  SELECT
     pt.id, pt.collective_id, pt.project_id, pt.title,
     COALESCE(pt.description, ''), pt.status,
     pt.assignee_partner, pt.assignee_agent, pt.created_by_partner,
     gen_random_uuid(), 'ticket', pt.created_at, pt.updated_at
  FROM project_tasks pt
  ON CONFLICT (id) DO NOTHING;

-- 5. Supporting partial indexes for the new assignee filters (dashboard
--    "my tasks", agent-detail "tasks this agent owns").
CREATE INDEX IF NOT EXISTS idx_tickets_assignee_partner
  ON tickets (collective_id, assignee_partner) WHERE assignee_partner IS NOT NULL;
CREATE INDEX IF NOT EXISTS idx_tickets_assignee_agent
  ON tickets (collective_id, assignee_agent) WHERE assignee_agent IS NOT NULL;

-- 6. Retire the registry-side tables. Deliverables first (FK → project_tasks),
--    then project_tasks. Formal Deliverables are deferred to a future
--    Consultancy/Store ADR (ADR-0072 §5).
DROP TABLE IF EXISTS project_deliverables;
DROP TABLE IF EXISTS project_tasks;

-- +goose Down
-- Best-effort, data-lossy reversal — a consolidation migration cannot restore the
-- rows that were merged/dropped. Recreates the registry tables structurally (in
-- their post-20260529123242 composite-FK form) and reverses the ticket changes.
CREATE TABLE IF NOT EXISTS project_tasks (
  id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id       UUID         NOT NULL REFERENCES collectives(id),
  project_id          UUID         NOT NULL,
  title               TEXT         NOT NULL,
  description         TEXT,
  status              TEXT         NOT NULL DEFAULT 'todo'
                      CHECK (status IN ('todo','in_progress','blocked','done')),
  assignee_partner    UUID,
  assignee_agent      UUID,
  created_by_partner  UUID         NOT NULL,
  created_by_agent    UUID,
  created_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  CONSTRAINT project_tasks_cid_id_key UNIQUE (collective_id, id),
  CONSTRAINT project_tasks_assignee_agent_fkey   FOREIGN KEY (collective_id, assignee_agent)   REFERENCES agents (collective_id, id),
  CONSTRAINT project_tasks_assignee_partner_fkey FOREIGN KEY (collective_id, assignee_partner) REFERENCES partners (collective_id, id),
  CONSTRAINT project_tasks_created_by_agent_fkey   FOREIGN KEY (collective_id, created_by_agent)   REFERENCES agents (collective_id, id),
  CONSTRAINT project_tasks_created_by_partner_fkey FOREIGN KEY (collective_id, created_by_partner) REFERENCES partners (collective_id, id),
  CONSTRAINT project_tasks_project_id_fkey FOREIGN KEY (collective_id, project_id) REFERENCES projects (collective_id, id) ON DELETE CASCADE,
  CHECK (assignee_partner IS NULL OR assignee_agent IS NULL)
);
CREATE INDEX IF NOT EXISTS idx_project_tasks_project    ON project_tasks (project_id, status);
CREATE INDEX IF NOT EXISTS idx_project_tasks_collective ON project_tasks (collective_id);

CREATE TABLE IF NOT EXISTS project_deliverables (
  id                  UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id       UUID         NOT NULL REFERENCES collectives(id),
  project_id          UUID         NOT NULL,
  task_id             UUID,
  title               TEXT         NOT NULL,
  content             TEXT,
  created_by_partner  UUID         NOT NULL,
  created_by_agent    UUID,
  created_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  updated_at          TIMESTAMPTZ  NOT NULL DEFAULT now(),
  CONSTRAINT project_deliverables_cid_id_key UNIQUE (collective_id, id),
  CONSTRAINT project_deliverables_created_by_agent_fkey   FOREIGN KEY (collective_id, created_by_agent)   REFERENCES agents (collective_id, id),
  CONSTRAINT project_deliverables_created_by_partner_fkey FOREIGN KEY (collective_id, created_by_partner) REFERENCES partners (collective_id, id),
  CONSTRAINT project_deliverables_project_id_fkey FOREIGN KEY (collective_id, project_id) REFERENCES projects (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT project_deliverables_task_id_fkey FOREIGN KEY (collective_id, task_id) REFERENCES project_tasks (collective_id, id) ON DELETE SET NULL
);
CREATE INDEX IF NOT EXISTS idx_project_deliverables_project    ON project_deliverables (project_id);
CREATE INDEX IF NOT EXISTS idx_project_deliverables_collective ON project_deliverables (collective_id);

DROP INDEX IF EXISTS idx_tickets_assignee_partner;
DROP INDEX IF EXISTS idx_tickets_assignee_agent;
ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_assignee_partner_fkey;
ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_assignee_agent_fkey;
ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_one_assignee;
ALTER TABLE tickets DROP CONSTRAINT IF EXISTS tickets_status_check;
UPDATE tickets SET status = CASE status
    WHEN 'todo'    THEN 'open'
    WHEN 'done'    THEN 'closed'
    WHEN 'blocked' THEN 'in_progress'
    ELSE status
  END;
ALTER TABLE tickets ALTER COLUMN status SET DEFAULT 'open';
ALTER TABLE tickets ADD CONSTRAINT tickets_status_check CHECK (status IN ('open','in_progress','closed'));
ALTER TABLE tickets DROP COLUMN IF EXISTS lifecycle;
ALTER TABLE tickets DROP COLUMN IF EXISTS assignee_partner;
ALTER TABLE tickets DROP COLUMN IF EXISTS assignee_agent;
-- NOTE: project_id is left nullable on Down. Re-adding NOT NULL would fail if any
-- standalone (project-less) tasks were created while this migration was applied.
