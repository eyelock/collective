-- +goose Up
-- ADR-0099 testing canary. Kai is the primary day-to-day test persona, so the
-- Directory/Network split needs to be legible at a glance from Kai's login:
--
--   * Kai introduces ONE associate of his own — Devi — so Kai's NETWORK shows
--     "My Associates = 1", and Devi appears in Kai's DIRECTORY.
--   * Kai is also a member of a small project (Studio fit-out, owned by Sam)
--     alongside RAVI, one of Sam's associates. So Kai sees Ravi in his DIRECTORY
--     via the shared ACTIVE project, but NOT in his Network (he didn't introduce
--     Ravi — that edge is Sam's).
--
-- Net canary: Kai → Directory associates = 2 (Devi, Ravi), Network = 1 (Devi).
-- If that ever drifts, a relationship-scoping regression is visible immediately.
-- Additive and idempotent; touches nothing in the riverside story or Sam's view.

-- 1. Kai's own associate — a plain partners row (associates carry no workspace,
--    ADR-0077; the member identity is a session token, not a login).
INSERT INTO partners (id, collective_id, username, display_name) VALUES
  ('00000000-0000-0000-0000-000000000023', '0c000000-0000-0000-0000-000000000000', 'devi', 'Devi (Frontend)')
ON CONFLICT (collective_id, username) DO NOTHING;

-- 2. The durable introducer edge: Kai vouches for Devi (tier='associate'),
--    scoped to Kai's workspace like every other bring-on-board edge.
INSERT INTO network_membership (id, collective_id, workspace_id, introducer_partner_id, member_partner_id, tier, annotation) VALUES
  ('e0000000-0000-0000-0000-000000000004', '0c000000-0000-0000-0000-000000000000',
   (SELECT id FROM workspaces WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND slug='kai'),
   '00000000-0000-0000-0000-000000000001',                       -- introducer: Kai (stable trio id)
   (SELECT id FROM partners WHERE collective_id='0c000000-0000-0000-0000-000000000000' AND username='devi'),
   'associate', 'Frontend specialist. My go-to for the build-side UI work.')
ON CONFLICT DO NOTHING;

-- 3. A small shared project — Sam owns it, Kai is on it. This is the
--    shared-active-project visibility path that lets Kai see Ravi.
INSERT INTO projects (id, collective_id, slug, display_name, description, created_by_partner) VALUES
  ('3b000000-0000-0000-0000-000000000002', '0c000000-0000-0000-0000-000000000000',
   'studio-fitout', 'Studio fit-out',
   'Sam and Kai on the studio fit-out; Sam pulled in Ravi for the posters.',
   '00000000-0000-0000-0000-000000000003')                       -- created_by: Sam
ON CONFLICT (collective_id, slug) DO NOTHING;

-- 4. Members: Sam (owner), Kai (member), Ravi (member — Sam's associate, pulled
--    in by his introducer). Ravi co-membering with Kai is what surfaces Ravi in
--    Kai's Directory.
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT p.id,
         (SELECT id FROM roles
            WHERE slug = CASE WHEN p.username = 'sam' THEN 'project.owner' ELSE 'project.member' END
              AND collective_id IS NULL),
         'project',
         '3b000000-0000-0000-0000-000000000002',
         p.collective_id
  FROM partners p
  WHERE p.collective_id = '0c000000-0000-0000-0000-000000000000'
    AND p.username IN ('sam', 'kai', 'ravi')
ON CONFLICT DO NOTHING;

-- +goose Down
DELETE FROM role_assignments WHERE scope_type='project' AND scope_id='3b000000-0000-0000-0000-000000000002';
DELETE FROM projects WHERE id='3b000000-0000-0000-0000-000000000002';
DELETE FROM network_membership WHERE id='e0000000-0000-0000-0000-000000000004';
DELETE FROM partners WHERE id='00000000-0000-0000-0000-000000000023';
