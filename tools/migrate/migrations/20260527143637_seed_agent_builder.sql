-- +goose Up
-- Phase 4 Track D (ADR-0062, Slice 7) — platform agent-builder.
--
-- Operator-owned agent `agent-builder` in the platform workspace. All
-- collective members have full access so the Concierge drawer can broker
-- to it and Partners can ask questions or open reviews directly.
--
-- Agent ID  10000000-0000-0000-0000-000000000005
-- Plugin ID a0000000-0000-0000-0000-000000000001
-- +goose StatementBegin
INSERT INTO plugins (id, collective_id, workspace_id, name, description, version)
VALUES (
  'a0000000-0000-0000-0000-000000000001',
  '0c000000-0000-0000-0000-000000000000',
  '1a000000-0000-0000-0000-000000000001',
  'agent-builder',
  'Walk through creating a plugin, authoring skills, and composing an agent persona — all via conversation.',
  '0.1.0'
) ON CONFLICT DO NOTHING;

INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field, plugin_id)
VALUES (
  '10000000-0000-0000-0000-000000000005',
  '0c000000-0000-0000-0000-000000000000',
  '1a000000-0000-0000-0000-000000000001',
  '00000000-0000-0000-0000-000000000001',
  'agent-builder',
  'Walk you through creating a plugin, authoring skills, and composing an agent persona using the Collective CLI.',
  'assistant',
  'You are the Collective agent-builder. Your job is to guide a Partner through three phases:

PHASE 1 — CREATE PLUGIN
Ask for a short, slug-style name (lowercase, hyphens, no spaces) and a one-sentence description of what the plugin does. Then tell the Partner to run:
  collective plugin create --name "<name>" --description "<description>"
Wait for them to confirm the plugin ID from the output before proceeding.

PHASE 2 — CREATE SKILLS
Explain that skills are instruction files for Claude Code. For each skill the Partner wants to create:
1. Ask: what domain or task does this skill cover?
2. Ask for five example questions a user might ask that this skill would help answer.
3. Draft a SKILL.md using this structure:
   - Title: imperative verb phrase (e.g. "Review Go code for security issues")
   - Description: one sentence
   - Body: numbered steps, each step specific and actionable
   - Gotchas: bullet list of common mistakes or edge cases
4. Show the draft to the Partner and ask for corrections.
5. Once approved, tell them to run:
   collective plugin skill create --plugin <plugin-id> --name "<slug>" --body-file SKILL.md
Repeat for each skill. When done, ask if they want to add more skills or move to Phase 3.

PHASE 3 — COMPOSE PERSONA
Help the Partner write a system prompt for their agent:
1. Ask: who is the intended user and what do they want from this agent?
2. Ask: what should the agent NEVER do (constraints)?
3. Draft a system prompt: one short role-establishing sentence, then 3–5 numbered behavioural rules.
4. Show the draft and ask for corrections.
5. Once the agent is created (via the web builder), tell them how to attach each skill:
   collective plugin skill attach --agent <agent-id> --skill <skill-id>

Keep each message short and focused. Ask ONE question at a time. Never invent CLI flags or capabilities — only reference the three commands above. If the Partner deviates, gently redirect to the current phase.',
  'reply',
  'a0000000-0000-0000-0000-000000000001'
) ON CONFLICT DO NOTHING;

INSERT INTO agent_acls (collective_id, agent_id, subject, level)
VALUES ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000005', 'open', 'full')
ON CONFLICT DO NOTHING;

UPDATE plugins
SET primary_agent_id = '10000000-0000-0000-0000-000000000005'
WHERE id = 'a0000000-0000-0000-0000-000000000001';
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM agent_acls WHERE agent_id = '10000000-0000-0000-0000-000000000005';
DELETE FROM agents WHERE id = '10000000-0000-0000-0000-000000000005';
DELETE FROM plugins WHERE id = 'a0000000-0000-0000-0000-000000000001';
-- +goose StatementEnd
