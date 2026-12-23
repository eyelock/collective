-- +goose Up
-- ADR-0095 — seeded template agents (copy-on-create).
--
-- tell-me-a-joke / tell-me-a-secret stop being Kai's seed-convenience rows and
-- become canonical COLLECTIVE-OWNED TEMPLATES (ADR-0094 scope, is_template
-- flag). Partner creation copies the CURRENT template set into the new
-- partner's workspace as partner-owned agents (fresh UUIDs); a one-time
-- backfill below gives the existing cast the same copies a fresh partner gets.
-- Copy-on-create ONLY — template edits never sync to existing copies.

-- is_template marks a collective-owned agent as a copy source. The CHECK ties
-- it to the collective scope: a partner-owned agent is never a template.
-- +goose StatementBegin
ALTER TABLE agents
  ADD COLUMN IF NOT EXISTS is_template BOOLEAN NOT NULL DEFAULT false;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents ADD CONSTRAINT agents_template_collective_scope CHECK (
  NOT is_template OR owner_scope = 'collective'
);
-- +goose StatementEnd

-- hidden_at is the partner-side soft-hide on their copy (hide ≠ delete; the
-- keep-CRUD rule). NULL = visible. Set/cleared via POST /v1/agents/{id}/hide
-- and /unhide. Hidden agents drop from /me lists, discovery, and the
-- directory but stay editable from the partner's own agents view.
-- +goose StatementBegin
ALTER TABLE agents
  ADD COLUMN IF NOT EXISTS hidden_at TIMESTAMPTZ;
-- +goose StatementEnd

-- Migrate the demo fixtures to collective-owned templates by their fixed
-- UUIDs (preserved): tell-me-a-joke (…0001), tell-me-a-secret (…0002). Only
-- ownership + the template flag move — ACLs (joke open=full, secret
-- open=denied) are untouched and carry onto every copy below. NULL the
-- owner_partner + workspace_id and flip the scope in lock-step (the ADR-0094
-- CHECK requires it).
-- +goose StatementBegin
UPDATE agents
  SET owner_scope   = 'collective',
      owner_partner = NULL,
      workspace_id  = NULL,
      is_template   = true
  WHERE id IN (
    '10000000-0000-0000-0000-000000000001',  -- tell-me-a-joke
    '10000000-0000-0000-0000-000000000002'   -- tell-me-a-secret
  );
-- +goose StatementEnd

-- The secret's seed description named Kai ("Restricted to Kai only.") — true
-- when it was Kai's row, wrong on every partner's copy. Re-describe the
-- TEMPLATE owner-neutrally so the casts below (and all future copies) carry
-- text that is true for whoever owns them.
-- +goose StatementBegin
UPDATE agents
  SET description = 'Returns a secret. Restricted to its owner by default.'
  WHERE id = '10000000-0000-0000-0000-000000000002';
-- +goose StatementEnd

-- One-time backfill (ADR-0095 §5): every EXISTING partner with a workspace
-- and no same-named agent gets a copy of each current template, so the
-- running cast matches what a fresh partner gets (Kai included — the flip
-- above just removed the originals from his workspace). Idempotent: the
-- (collective_id, owner_partner, name) unique key arbitrates ON CONFLICT, and
-- the ACL copy only fires for rows this statement actually inserted.
-- Associates (no workspace) are excluded by the slug=username join (ADR-0017).
-- +goose StatementBegin
WITH templates AS (
  SELECT id, collective_id, name, description, classification, system_prompt, response_field
  FROM agents
  WHERE is_template AND owner_scope = 'collective' AND withdrawn_at IS NULL
),
homes AS (
  SELECT p.id AS partner_id, p.collective_id, w.id AS workspace_id
  FROM partners p
  JOIN workspaces w ON w.collective_id = p.collective_id AND w.slug = p.username
),
seeded AS (
  INSERT INTO agents (collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field)
  SELECT t.collective_id, h.workspace_id, h.partner_id, t.name, t.description, t.classification, t.system_prompt, t.response_field
  FROM templates t
  JOIN homes h ON h.collective_id = t.collective_id
  ON CONFLICT (collective_id, owner_partner, name) DO NOTHING
  RETURNING id, collective_id, name
)
INSERT INTO agent_acls (collective_id, agent_id, subject, level)
SELECT s.collective_id, s.id, ta.subject, ta.level
FROM seeded s
JOIN templates t ON t.collective_id = s.collective_id AND t.name = s.name
JOIN agent_acls ta ON ta.agent_id = t.id;
-- +goose StatementEnd

-- +goose Down
-- Remove the backfilled per-partner copies BEFORE restoring the canonical
-- rows to Kai — his copy collides with the restore on the
-- (collective_id, owner_partner, name) key. Destructive for any partner-owned
-- agent named exactly like a template (including edited copies); acceptable
-- at 0.x and only meaningful on a dev DB. Rows referenced by non-cascading
-- FKs (e.g. task assignees) will block this delete — resolve those by hand.
-- +goose StatementBegin
DELETE FROM agents
  WHERE owner_scope = 'partner'
    AND name IN (SELECT name FROM agents WHERE is_template);
-- +goose StatementEnd

-- Restore the demo fixtures to Kai-owned partner scope (the pre-0095 seed
-- shape, original description included) before dropping the columns.
-- +goose StatementBegin
UPDATE agents
  SET owner_scope   = 'partner',
      owner_partner = '00000000-0000-0000-0000-000000000001',
      workspace_id  = '1a000000-0000-0000-0000-000000000001',
      is_template   = false,
      hidden_at     = NULL
  WHERE id IN (
    '10000000-0000-0000-0000-000000000001',
    '10000000-0000-0000-0000-000000000002'
  );
-- +goose StatementEnd
-- +goose StatementBegin
UPDATE agents
  SET description = 'Returns a secret. Restricted to Kai only.'
  WHERE id = '10000000-0000-0000-0000-000000000002';
-- +goose StatementEnd

-- +goose StatementBegin
ALTER TABLE agents DROP CONSTRAINT IF EXISTS agents_template_collective_scope;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN IF EXISTS is_template;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE agents DROP COLUMN IF EXISTS hidden_at;
-- +goose StatementEnd
