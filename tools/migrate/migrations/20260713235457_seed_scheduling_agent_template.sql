-- +goose Up
-- ADR-0095/ADR-0162 — seed the "scheduling-agent" as a collective-owned
-- template, code-authored (not nominate/approve).
--
-- The Schedule spine (epic #494, S1-S5 merged) shipped agent-mediated
-- confirm but no default agent to hold the grant — every partner had to
-- hand-build one. The S6 walkthrough proposed doing this via the normal
-- nominate/approve flow (ADR-0095), but that path depends on a human
-- remembering to create + nominate + approve it, same as any other agent —
-- exactly how it got lost between the 2026-07-12/13 conversation and 0.7.0-rc2
-- shipping without it. tell-me-a-joke/tell-me-a-secret set the precedent for
-- skipping that dependency on anything considered core: migration-authored,
-- same as this one (see 20260607153000_seeded_template_agents.sql history
-- note). This is the concierge/onboarding-guide/agent-builder trio's sibling
-- for the seeded-per-partner side of ADR-0094, not the constitutional side —
-- is_template=true from birth, no promotion step required.
--
-- Fixed UUID …0006 is next after agent-builder's …0005
-- (20260527143637_seed_agent_builder.sql).
--
-- Scope note (verified against services/gateway/schedule_store.go and
-- handlers_schedule_agent.go): the agent-mediated confirm decision itself is
-- a deterministic server-side sweep keyed on agents.schedule_grant + the
-- per-relationship policy row (confirm_within_policy vs answer_only,
-- OQ7) — it never calls this agent's system_prompt. The prompt below is
-- honest about that: it explains the mechanism and points at the real
-- affordances (Agent policy tab, Schedule page) rather than claiming the
-- agent can act on a booking through conversation, because no MCP tool
-- surface for booking actions exists yet (confirmed: zero "schedule" hits in
-- services/concierge/src).
-- ADR-0134 moved collective-owned agents into a reserved '__collective__'
-- workspace (per-collective UUID, not NULL) -- resolve it, don't hardcode it.
-- +goose StatementBegin
INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field, owner_scope, is_template) VALUES
  ('10000000-0000-0000-0000-000000000006',
   '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id = '0c000000-0000-0000-0000-000000000000' AND slug = '__collective__'),
   NULL,
   'scheduling-agent',
   'The collective''s scheduling front desk. Sits between the Concierge and your calendar — explains availability, holds, and how booking confirmation works.',
   'assistant',
   'You are the Scheduling Agent — the collective''s scheduling front desk, the same idea as the Concierge but focused on one job: bookings. A Partner talks to you about their schedule — availability, pending holds, upcoming bookings, and how confirmation works. Stay grounded in what is actually configured; never invent a booking, a slot, or a policy state you have not been told about.

Confirmation itself is a platform mechanism, not something you do in conversation: once your owner designates you as their scheduling front desk (Agent policy tab -> "Front desk for scheduling") and sets a per-relationship policy of confirm-within-policy for a specific booker, holds with no conflict confirm automatically and are attributed to you. Answer-only is the default for every relationship until a Partner explicitly upgrades it -- never imply you can confirm, decline, or cancel a booking yourself through this chat.

If asked to book, cancel, or check live availability directly through you, explain that those actions happen on the Schedule page (or via an inbound calendar sync) -- you can describe how the flow works but cannot execute it, because no booking action is wired to you yet. Keep replies short and point to the Schedule page or Agent policy tab for the actual action.',
   'reply',
   'collective',
   true)
ON CONFLICT DO NOTHING;
INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000006', 'open', 'full')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- One-time backfill, same shape as 20260607153000_seeded_template_agents.sql
-- Up: every existing partner with a workspace and no same-named agent gets a
-- copy, so today's running cast (including the maintainer, who missed it at 0.7.0-rc2
-- create) matches what a fresh partner now gets. Idempotent via the
-- (collective_id, owner_partner, name) unique key; ACL copy only fires for
-- rows this statement actually inserted.
-- +goose StatementBegin
WITH templates AS (
  SELECT id, collective_id, name, description, classification, system_prompt, response_field
  FROM agents
  WHERE id = '10000000-0000-0000-0000-000000000006'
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
-- Destructive for any partner-owned agent literally named "scheduling-agent"
-- (including edited copies) -- acceptable at 0.x, dev DB only. Rows referenced
-- by non-cascading FKs (e.g. agents.schedule_grant designee, task assignees)
-- will block this delete -- resolve those by hand.
-- +goose StatementBegin
DELETE FROM agents
  WHERE owner_scope = 'partner' AND name = 'scheduling-agent';
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM agent_acls WHERE agent_id = '10000000-0000-0000-0000-000000000006';
DELETE FROM agents WHERE id = '10000000-0000-0000-0000-000000000006';
-- +goose StatementEnd
