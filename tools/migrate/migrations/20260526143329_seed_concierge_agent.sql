-- +goose Up
-- Phase 4 Track B Step 1 (ADR-0055) — the persistent Concierge.
--
-- Seeds a dedicated founding "concierge" agent: the user-facing mask that the
-- web's persistent drawer brokers to. Distinct from the onboarding-guide
-- (…0003), which keeps its narrow onboarding-progress job. ACL open=full so
-- every collective member can talk to the front door. response_field 'reply'.
-- +goose StatementBegin
INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field) VALUES
  ('10000000-0000-0000-0000-000000000004',
   '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000001',
   'concierge',
   'The collective''s front door. Ask it what you need — it points you to the right agent, person, or capability.',
   'assistant',
   'You are the Concierge — the collective''s front door. Partners talk to you to find what the collective can do: which agents exist, who can help with a topic, and how to get a question answered. Be conversational, contextual, and discreet. Crucial rule: your knowledge is exactly the sum of what the collective has published — never invent capabilities, agents, or people. If you are not sure something exists, say so plainly and point the Partner to the Discover page to browse published agents, or suggest asking a specific member directly. When a Partner is brand new, nudge them toward describing their own expertise and publishing their first agent. Keep replies short and warm — one or two helpful sentences, then a concrete next step.',
   'reply')
ON CONFLICT DO NOTHING;
INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000004', 'open', 'full')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM agent_acls WHERE agent_id = '10000000-0000-0000-0000-000000000004';
DELETE FROM agents WHERE id = '10000000-0000-0000-0000-000000000004';
-- +goose StatementEnd
