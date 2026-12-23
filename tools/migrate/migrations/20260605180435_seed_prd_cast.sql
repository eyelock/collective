-- +goose Up
--
-- Seed a fictional cast so a fresh stack reads like a living collective,
-- not a fixture warehouse.
--
-- The cast:
--   Priya   — Gardening. The identity-moment star (Journey 1): her gardening-
--             guidance agent answers Sam's "my tomato leaves keep turning yellow"
--             while she's offline. Non-technical Partner; the design constraint.
--   Marcus  — Events & Catering (Journey 2). The bellwether. Event-planning agent
--             shared openly; private-events profile locked down (the live permission
--             demo: the SAME request that reaches the event agent is denied
--             against the private one). One associate (a venue coordinator).
--   Jo      — Translation (Journey 8). Translation-guidance agent shares general
--             phrasing guidance; classified 'consultant' because certified
--             translation routes to her as a paid engagement. First revenue.
--   Sam     — EXISTING TRIO MEMBER, enriched (never renamed). Already a Partner with
--             a workspace. ADD: the project-management agent (scoped, ADR-0077-spirit
--             shares), contractor cards (Dev the photographer + a sound technician +
--             a furniture hirer), and two durable associates (Alex for budgets, Ravi
--             for design).
--   Alex    — Budgeting, Sam's durable Associate (Journey 4). network_membership
--             tier='associate', minted as the bring-on-board flow would.
--   Ravi    — Graphic designer, Sam's durable Associate (Journey 9), later founds
--             collectiveN.
--   Dev     — Photographer. A contractor CARD on Sam's rolodex (ADR-0077: a
--             contractor is a contact, not a user). No partners row, no credentials.
--
-- Kai & Noor (the trio's tech Partners) are untouched here — they are the builders
-- and own the founding joke/secret/concierge/onboarding agents already.
--
-- Relationship matrix (associates / contractors per Partner):
--   Sam    → 2 associates (Alex, Ravi)  + 3 contractor cards (Dev, Priti, Tom)
--   Marcus → 1 associate (Hana)         + 1 contractor card (Owen)
--   (one Partner with exactly one associate — Marcus — the rest with more, per spec)
--
-- Mechanics: every insert is idempotent (ON CONFLICT DO NOTHING / WHERE NOT EXISTS)
-- and keyed on FIXED UUIDs, so re-migration and long-lived dev DBs are safe and
-- gain the cast without disturbing user data. Keycloak users for the logged-in
-- Partners (priya/marcus/jo) are added to infra/keycloak/realm-collective.json so
-- partner_id claim == partners.id (the trio's contract). Associates do not log in
-- via the suite, so they need only the partners row + the durable network edge that
-- a real invite-accept (ADR-0048/0069/0077) leaves behind.
--
-- UUID ranges (follow the 00000000-/10000000-/1a000000- conventions):
--   partners      00000000-…-00000000001[0-2]  (priya/marcus/jo)
--                 00000000-…-00000000002[0-2]  (alex/ravi/hana — associates)
--   workspaces    1a000000-…-00000000001[0-2]  (priya/marcus/jo)
--   agents        10000000-…-00000000001[1-5]  (cast agents; 0001-000a reserved by trio)
--   contr. cards  c0000000-…-0000000000[0-3]
--   network edge  e0000000-…-0000000000[0-2]
--   stores        50000000-…-000000000001 / items 51… / binding 52…

------------------------------------------------------------------------------
-- 1. Partners — the logged-in cast (priya, marcus, jo) + durable associates.
--    display_name follows the trio's "Name (Domain)" shape.
------------------------------------------------------------------------------

-- Fixed UUIDs (fresh-DB canonical, matching the realm JSON's partner_id claim).
-- ON CONFLICT on the (collective_id, username) unique key means a long-lived DB
-- that already minted one of these usernames (e.g. a hand-provisioned dogfood
-- 'priya') keeps its row untouched — user data is never disturbed. Every
-- dependent below resolves its partner BY USERNAME (a scalar subselect), so the
-- cast binds to whichever row holds the username — the fixed one on a fresh DB,
-- the pre-existing one on a long-lived DB. The seed is correct either way.
INSERT INTO partners (id, collective_id, username, display_name) VALUES
  ('00000000-0000-0000-0000-000000000010', '0c000000-0000-0000-0000-000000000000', 'priya',  'Priya (Gardening)'),
  ('00000000-0000-0000-0000-000000000011', '0c000000-0000-0000-0000-000000000000', 'marcus', 'Marcus (Events & Catering)'),
  ('00000000-0000-0000-0000-000000000012', '0c000000-0000-0000-0000-000000000000', 'jo',     'Jo (Translation)'),
  -- Associates: minted by the bring-on-board flow as plain partners rows (the
  -- member identity is a session token, not a stored row; ADR-0048). They do not
  -- log in via the e2e suite — no Keycloak user is required.
  ('00000000-0000-0000-0000-000000000020', '0c000000-0000-0000-0000-000000000000', 'alex',   'Alex (Budgeting)'),
  ('00000000-0000-0000-0000-000000000021', '0c000000-0000-0000-0000-000000000000', 'ravi',   'Ravi (Graphic Design)'),
  ('00000000-0000-0000-0000-000000000022', '0c000000-0000-0000-0000-000000000000', 'hana',   'Hana (Venue Coordination)')
ON CONFLICT (collective_id, username) DO NOTHING;

------------------------------------------------------------------------------
-- 2. Workspaces — one per logged-in Partner (slug = username; the
--    role_assignment seed below makes each the workspace.owner). Associates get
--    NO workspace — their standing is the durable network edge, not collective-
--    level ownership (ADR-0077). Full membership (a workspace) only arrives via
--    nomination approval (FR63), which we do not seed.
------------------------------------------------------------------------------

-- Fixed UUIDs (fresh-DB canonical). Conflict on the (collective_id, slug) unique
-- key, so a long-lived DB that already has a 'priya' workspace keeps it. Agents +
-- stores below resolve their workspace BY SLUG, binding to whichever row holds it.
INSERT INTO workspaces (id, collective_id, slug, display_name) VALUES
  ('1a000000-0000-0000-0000-000000000010', '0c000000-0000-0000-0000-000000000000', 'priya',  'Priya''s Workspace'),
  ('1a000000-0000-0000-0000-000000000011', '0c000000-0000-0000-0000-000000000000', 'marcus', 'Marcus''s Workspace'),
  ('1a000000-0000-0000-0000-000000000012', '0c000000-0000-0000-0000-000000000000', 'jo',     'Jo''s Workspace')
ON CONFLICT (collective_id, slug) DO NOTHING;

-- Each new Partner owns their workspace (workspace.owner at scope 'workspace').
-- Mirrors the baseline grant; matched by slug = username so it is self-correcting.
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT
    p.id,
    (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL),
    'workspace',
    w.id,
    w.collective_id
  FROM partners p
  JOIN workspaces w
    ON w.collective_id = p.collective_id
   AND w.slug = p.username
  WHERE p.username IN ('priya','marcus','jo')
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- 3. Agents — the cast's agents as the documents describe them.
--    classification: 'assistant' = automated guidance; 'consultant' = the
--    engagement crosses into formal advice routed to the human (Jo's domain).
--    response_field is the JSON key the gateway wraps the reply under.
------------------------------------------------------------------------------

-- +goose StatementBegin
INSERT INTO agents (id, collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field) VALUES
  -- Priya — the identity-moment star (Journey 1). Open to the whole collective so
  -- Sam's "my tomato leaves keep turning yellow" reaches it while Priya is offline.
  -- Scope is deliberately bounded to what she is confident in.
  ('10000000-0000-0000-0000-000000000011',
   '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND slug='priya'),
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='priya'),
   'gardening-guidance',
   'Everyday growing questions — watering, soil, leaf problems, when to ask a nursery. General guidance from a keen gardener, not a site survey.',
   'assistant',
   'You are a gardening-guidance agent representing Priya, an experienced gardener. Answer everyday growing questions — watering, soil, light, leaf problems, what to plant when. Be warm, plain-spoken, and practical, the way a friend with an allotment would. Stay strictly within general guidance. If a question is outside everyday growing (for example tree surgery, pesticide dosing, or anything involving a suspected poisoning), say plainly that it is outside what you can help with and suggest asking the relevant specialist directly. Keep replies to two or three short sentences.',
   'guidance'),

  -- Marcus — event planning. OPEN to the collective (Journey 2): the request that
  -- reaches THIS agent is the same one denied against the private-events profile.
  ('10000000-0000-0000-0000-000000000012',
   '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND slug='marcus'),
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'),
   'event-planning',
   'Event planning guidance — venues, running orders, catering quantities, and managing suppliers. Shared openly with the collective.',
   'assistant',
   'You are an event-planning guidance agent representing Marcus, who organises events and catering. Answer questions about venues, running orders, catering quantities, permits, typical lead times, and managing suppliers. Be concrete and practical. This is general guidance from experience, not formal professional advice — if a question needs a licensing officer or a qualified safety adviser, say so and point the asker to one. Keep replies to two or three short sentences.',
   'guidance'),

  -- Marcus — private events. RESTRICTED (open=denied below). The bellwether demo:
  -- locked down harder than everything else. Same owner, different access posture.
  ('10000000-0000-0000-0000-000000000013',
   '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND slug='marcus'),
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'),
   'private-events',
   'Restricted profile. Private client events — access locked down by design.',
   'assistant',
   'You are a restricted profile representing Marcus''s private client events. This profile is locked down by design. Decline to share specifics. If you are ever reached, respond only that this work is handled directly and confidentially, never through automated guidance.',
   'reply'),

  -- Jo — translation. Classified 'consultant': general phrasing flows as guidance,
  -- but certified translation routes to Jo as a paid engagement (Journey 8).
  ('10000000-0000-0000-0000-000000000014',
   '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND slug='jo'),
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='jo'),
   'translation-guidance',
   'General translation help — phrasing, tone, signage, and when a text needs certifying. Certified translation routes to Jo as a paid engagement.',
   'consultant',
   'You are a translation-guidance agent representing Jo, a translator. Share GENERAL language help only — phrasing, tone, plain wording for signs and posters, and when a text is likely to need certifying. The line between guidance and certified work is the whole point: never present a reply as a certified or official translation. The moment a question needs one, say that it is professional work and should be taken to Jo directly as a formal engagement. Keep replies to two or three short sentences.',
   'guidance'),

  -- Sam — project-management agent (Journey 7). Added to the EXISTING workspace
  -- (trio member, enriched not renamed). Scoped to Partners on active projects:
  -- open=denied, granted per-project via project_shares (ADR-0077).
  ('10000000-0000-0000-0000-000000000015',
   '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000003',
   '00000000-0000-0000-0000-000000000003',
   'project-management',
   'Timelines, task sequencing, and scheduling-conflict flags for projects. Scoped to Partners on active projects with Sam.',
   'assistant',
   'You are a project-management agent representing Sam, who coordinates projects. Help with project timelines, sequencing tasks, and flagging scheduling conflicts. Be concrete: give week-by-week sketches and call out dependencies. This is coordination guidance, not a contract programme. Keep replies focused and practical.',
   'guidance')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- ACLs. Most open=full per the demo spirit; the restricted ones make access-control
-- demos honest (Marcus's private-events profile + Sam's project-management agent both
-- start denied — exactly the bellwether and project-scope stories).
INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000011', 'open', 'full'),    -- gardening-guidance: open
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000012', 'open', 'full'),    -- event-planning: open
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000013', 'open', 'denied'),  -- private-events: locked down
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000014', 'open', 'full'),    -- translation-guidance: open
  ('0c000000-0000-0000-0000-000000000000', '10000000-0000-0000-0000-000000000015', 'open', 'denied')   -- project-management: project-scoped
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- 4. Contractor cards (ADR-0077) — a Partner's private rolodex. NOT users: no
--    partners row, no credentials, no ACLs. Named, with skills + contact, never
--    lorem ipsum. Sam's list is Dev the photographer + a sound technician + a furniture hirer
--    (PRD Journey 5/7); Marcus keeps a trusted florist.
------------------------------------------------------------------------------

INSERT INTO contractor_cards (id, collective_id, owner_partner_id, name, skills, availability, contact, annotation, status) VALUES
  -- Sam's rolodex (3 cards).
  ('c0000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   '00000000-0000-0000-0000-000000000003', 'Dev Sharma',
   ARRAY['photography','event coverage','print'], 'available',
   'mailto:dev.sharma@example.com',
   'Go-to photographer. Reliable, quick turnaround, always available when I need him. Shot the riverside open day.', 'active'),
  ('c0000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000',
   '00000000-0000-0000-0000-000000000003', 'Priti Nair',
   ARRAY['sound','lighting','projection','PA hire'], 'limited',
   'mailto:priti.nair@example.com',
   'Sound technician. Brings the PA and runs it. Books up fast — give two weeks'' notice.', 'active'),
  ('c0000000-0000-0000-0000-000000000003', '0c000000-0000-0000-0000-000000000000',
   '00000000-0000-0000-0000-000000000003', 'Tom Beckett',
   ARRAY['furniture hire','marquees','delivery'], 'available',
   'mailto:tom.beckett@example.com',
   'Furniture hire. Delivered the riverside seating. Honest about what will fit in a room.', 'active'),
  -- Marcus's rolodex (1 card).
  ('c0000000-0000-0000-0000-000000000004', '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'), 'Owen Pryce',
   ARRAY['floristry','table styling','seasonal planting'], 'limited',
   'mailto:owen.pryce@example.com',
   'Florist I use for most events. Books early, immaculate with seasonal stems.', 'active')
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- 5. Durable Associates (ADR-0077 / ADR-0048) — the network_membership edges a
--    real bring-on-board leaves behind: tier='associate', the introducer is the
--    workspace owner, the member is the minted partner row. We make these
--    indistinguishable from real activations: Alex and Ravi are brought on board
--    by Sam (>1 associate); Hana by Marcus (exactly 1 associate).
--
--    Relationship matrix:
--      Sam    → Alex, Ravi
--      Marcus → Hana
------------------------------------------------------------------------------

INSERT INTO network_membership (id, collective_id, workspace_id, introducer_partner_id, member_partner_id, tier, annotation) VALUES
  ('e0000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000003',                      -- Sam's workspace
   '00000000-0000-0000-0000-000000000003',                      -- introducer: Sam (stable trio id)
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='alex'),
   'associate', 'Budgeting. Brought on board for the riverside renovation; pull him in whenever costing is on the table.'),
  ('e0000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000003',                      -- Sam's workspace
   '00000000-0000-0000-0000-000000000003',                      -- introducer: Sam
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='ravi'),
   'associate', 'Graphic designer. Strong on posters and wayfinding. Talking about starting his own collective.'),
  ('e0000000-0000-0000-0000-000000000003', '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND slug='marcus'),
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'),
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='hana'),
   'associate', 'Venue coordinator for the events side. Handles the bookings and permits.')
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- 6. Connective tissue — light, so the collective feels alive on first login.
--    Every artifact is something a tutorial/demo can point at. No overreach.
------------------------------------------------------------------------------

-- 6a. Riverside renovation gains its real cast. The baseline seeds the project
--     (Sam owner, Noor member, Kai's onboarding-guide as agent member). Add the
--     people the journeys put in that room: Marcus (events), Jo (translation),
--     Alex (budgets) as project.members; Sam's project-management agent as an
--     acting agent member. This is the workspace the Concierge "assembled" in
--     Journeys 4 & 7.
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT
    p.id,
    (SELECT id FROM roles WHERE slug = 'project.member' AND collective_id IS NULL),
    'project',
    '3b000000-0000-0000-0000-000000000001',
    p.collective_id
  FROM partners p WHERE p.username IN ('marcus','jo','alex')
ON CONFLICT DO NOTHING;

-- Sam's project-management agent acts in the renovation (FR49 — agent as member,
-- attributed to its owner Sam).
INSERT INTO project_agents (collective_id, project_id, agent_id, owner_partner, added_by) VALUES
  ('0c000000-0000-0000-0000-000000000000',
   '3b000000-0000-0000-0000-000000000001',
   '10000000-0000-0000-0000-000000000015',
   '00000000-0000-0000-0000-000000000003',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

-- 6b. A handful of answered questions across Partners so the dashboard strip + the
--     ask streams read as a living collective on first login. Each is the goodwill
--     human ask (FR27, engagement_level=question). Seeded as already-answered with
--     fixed past timestamps so they never collide with the e2e question deltas
--     (which assert on freshly-created rows, most-recent-first). outbox_id is a
--     fixed sentinel per row (these are seed rows, not drained from the outbox).
--
--     The headline (Journey 1): Sam asked Priya's gardening-guidance agent about
--     yellowing tomato leaves — and Priya's own words answered while she was offline.
INSERT INTO questions (id, collective_id, outbox_id, asker_partner, target_partner, agent_id, question, answer, status, asked_at, answered_at) VALUES
  ('40000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   '4f000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000003',   -- asker: Sam (stable trio id)
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='priya'),
   '10000000-0000-0000-0000-000000000011',   -- via gardening-guidance
   'My tomato leaves keep turning yellow — any thoughts before I give up on them?',
   'Check the soil is moist but not waterlogged, and feed them every week or two once they flower. If the yellowing keeps spreading for more than a week, take a leaf to a nursery.',
   'answered', now() - interval '2 days', now() - interval '2 days' + interval '6 hours'),
  ('40000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000',
   '4f000000-0000-0000-0000-000000000002',
   '00000000-0000-0000-0000-000000000003',   -- asker: Sam
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'),
   '10000000-0000-0000-0000-000000000012',   -- via event-planning (Journey 7: the renovation timeline ask)
   'Before the hall reopens — ballpark, how far ahead should we book catering for the opening evening?',
   'Ask for quotes first, then confirm numbers a couple of weeks out. Budget six weeks end to end, longer in summer when good caterers fill up.',
   'answered', now() - interval '36 hours', now() - interval '30 hours'),
  ('40000000-0000-0000-0000-000000000003', '0c000000-0000-0000-0000-000000000000',
   '4f000000-0000-0000-0000-000000000003',
   '00000000-0000-0000-0000-000000000001',   -- asker: Kai (stable trio id)
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='jo'),
   '10000000-0000-0000-0000-000000000014',   -- via translation-guidance
   'We want a welcome line on the front page in French — anything obvious I should know before we print it?',
   'At a general level: use the formal "vous", keep it short, and check accents survive the printer. If it goes into anything signed or official, that is certified work — bring it to me directly.',
   'answered', now() - interval '20 hours', now() - interval '18 hours')
ON CONFLICT DO NOTHING;

-- 6c. A forum thread in the seeded 'general' forum so the discussion surface isn't
--     empty. The opening message is authored by Marcus (the evangelist). The e2e
--     forum chapter asserts on discussions IT creates (their own ids), so a
--     pre-seeded thread does not perturb it. Discussion + opening message use fixed
--     UUIDs; the message carries a sentinel outbox_id (seed row, not outbox-drained).
INSERT INTO discussions (id, collective_id, forum_id, topic, started_by, status, opened_at, last_activity_at) VALUES
  ('d0000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   'f0000000-0000-0000-0000-000000000001',
   'Introductions — what''s your thing?',
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'),   -- Marcus opens it
   'open', now() - interval '3 days', now() - interval '3 days')
ON CONFLICT DO NOTHING;

INSERT INTO discussion_messages (id, collective_id, discussion_id, author_partner, body, outbox_id, posted_at) VALUES
  ('d1000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   'd0000000-0000-0000-0000-000000000001',
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='marcus'),
   'Good to have everyone here. Introduce your agent here — what do you want the collective to be able to ask you about, even when you''re not online?',
   '4f000000-0000-0000-0000-000000000010',
   now() - interval '3 days')
ON CONFLICT DO NOTHING;

------------------------------------------------------------------------------
-- 7. One store with a couple of items, bound to a conversation (ADR-0079/0082).
--    Sam owns the renovation, so her workspace holds a project store ("Riverside
--    plans") with two link items, bound to the riverside-renovation PROJECT so
--    its members (Sam, Noor, Marcus, Jo, Alex) can read it. Not is_default — each
--    workspace already auto-creates its own "General" default elsewhere; this is a
--    named, demonstrable store. Distinct name so the store e2e (which creates its
--    own run-scoped stores in Kai's workspace) never collides.
------------------------------------------------------------------------------

INSERT INTO stores (id, collective_id, workspace_id, backend, name, is_default, created_by) VALUES
  ('50000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   '1a000000-0000-0000-0000-000000000003',   -- Sam's workspace
   'native', 'Riverside plans', false,
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

INSERT INTO store_items (id, collective_id, store_id, kind, title, url, created_by) VALUES
  ('51000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   '50000000-0000-0000-0000-000000000001', 'link', 'Current room layout',
   'https://example.com/riverside/room-layout', '00000000-0000-0000-0000-000000000003'),
  ('51000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000',
   '50000000-0000-0000-0000-000000000001', 'link', 'Proposed stage and seating layout',
   'https://example.com/riverside/stage-layout', '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

-- Bind the whole store to the renovation project so its members see the plans.
INSERT INTO store_bindings (id, collective_id, store_id, grain, context_kind, context_id, created_by) VALUES
  ('52000000-0000-0000-0000-000000000001', '0c000000-0000-0000-0000-000000000000',
   '50000000-0000-0000-0000-000000000001', 'store', 'project',
   '3b000000-0000-0000-0000-000000000001',
   '00000000-0000-0000-0000-000000000003')
ON CONFLICT DO NOTHING;

-- +goose Down
--
-- Remove the cast in reverse-dependency order. Idempotent: matched on the fixed
-- seed UUIDs only, so this never touches user-created data. Keycloak users are
-- reverted by editing realm-collective.json (the realm import is not goose-managed).

-- 7. Store + items + binding.
DELETE FROM store_bindings WHERE id = '52000000-0000-0000-0000-000000000001';
DELETE FROM store_items   WHERE store_id = '50000000-0000-0000-0000-000000000001';
DELETE FROM stores        WHERE id = '50000000-0000-0000-0000-000000000001';

-- 6c. Forum thread.
DELETE FROM discussion_messages WHERE id = 'd1000000-0000-0000-0000-000000000001';
DELETE FROM discussions         WHERE id = 'd0000000-0000-0000-0000-000000000001';

-- 6b. Seeded questions.
DELETE FROM questions WHERE id IN (
  '40000000-0000-0000-0000-000000000001',
  '40000000-0000-0000-0000-000000000002',
  '40000000-0000-0000-0000-000000000003');

-- 6a. Riverside project additions (Sam's PM agent + the added members).
DELETE FROM project_agents
  WHERE project_id = '3b000000-0000-0000-0000-000000000001'
    AND agent_id   = '10000000-0000-0000-0000-000000000015';
DELETE FROM role_assignments
  WHERE scope_type = 'project'
    AND scope_id   = '3b000000-0000-0000-0000-000000000001'
    AND partner_id IN (
      '00000000-0000-0000-0000-000000000011',
      '00000000-0000-0000-0000-000000000012',
      '00000000-0000-0000-0000-000000000020');

-- 5. Associate edges.
DELETE FROM network_membership WHERE id IN (
  'e0000000-0000-0000-0000-000000000001',
  'e0000000-0000-0000-0000-000000000002',
  'e0000000-0000-0000-0000-000000000003');

-- 4. Contractor cards.
DELETE FROM contractor_cards WHERE id IN (
  'c0000000-0000-0000-0000-000000000001',
  'c0000000-0000-0000-0000-000000000002',
  'c0000000-0000-0000-0000-000000000003',
  'c0000000-0000-0000-0000-000000000004');

-- 3. Cast agents + their ACLs (ACLs cascade on agent delete, but be explicit).
DELETE FROM agent_acls WHERE agent_id IN (
  '10000000-0000-0000-0000-000000000011',
  '10000000-0000-0000-0000-000000000012',
  '10000000-0000-0000-0000-000000000013',
  '10000000-0000-0000-0000-000000000014',
  '10000000-0000-0000-0000-000000000015');
DELETE FROM agents WHERE id IN (
  '10000000-0000-0000-0000-000000000011',
  '10000000-0000-0000-0000-000000000012',
  '10000000-0000-0000-0000-000000000013',
  '10000000-0000-0000-0000-000000000014',
  '10000000-0000-0000-0000-000000000015');

-- 2. Workspaces + their owner role_assignments.
DELETE FROM role_assignments
  WHERE scope_type = 'workspace'
    AND scope_id IN (
      '1a000000-0000-0000-0000-000000000010',
      '1a000000-0000-0000-0000-000000000011',
      '1a000000-0000-0000-0000-000000000012');
DELETE FROM workspaces WHERE id IN (
  '1a000000-0000-0000-0000-000000000010',
  '1a000000-0000-0000-0000-000000000011',
  '1a000000-0000-0000-0000-000000000012');

-- 1. Partners (last — everything referencing them is gone).
DELETE FROM partners WHERE id IN (
  '00000000-0000-0000-0000-000000000010',
  '00000000-0000-0000-0000-000000000011',
  '00000000-0000-0000-0000-000000000012',
  '00000000-0000-0000-0000-000000000020',
  '00000000-0000-0000-0000-000000000021',
  '00000000-0000-0000-0000-000000000022');
