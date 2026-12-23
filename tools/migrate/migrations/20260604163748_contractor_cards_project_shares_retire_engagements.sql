-- +goose Up
--
-- ADR-0077: Contractors are contacts, Associates are durable, assignments
-- dissolve into 2-party projects. This migration:
--   1. adds contractor_cards (a Partner's rolodex entry — not a user)
--   2. adds project_shares (the engagement_shares mirror, re-anchored to projects)
--   3. retires the project-engagement container (project_engagements,
--      engagement_shares, scope_type='engagement' role_assignments, the
--      engagement.associate role, the engagement:* permission slugs)
--   4. drops contractor-tier network edges and constrains tier to 'associate'
--   5. constrains invitations to associate-only (contractor_profiles is KEPT —
--      it is the partner self-profile, not the contractor card; see footnote)

-- 1. Contractor cards — a Partner's private rolodex entry (FR6/FR8). NOT a user:
-- no partners-row FK for the contact. A card grants nothing. member_partner_id
-- is set only once the card is brought on board (history link to the minted
-- Associate). collective_id scoped per ADR-0014; composite-FK to owner per ADR-0067.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS contractor_cards (
  id                UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id     UUID NOT NULL REFERENCES collectives(id),
  owner_partner_id  UUID NOT NULL,                    -- whose rolodex (the Partner)
  name              TEXT NOT NULL,
  skills            TEXT[] NOT NULL DEFAULT '{}',
  availability      TEXT NOT NULL DEFAULT 'unavailable'
                    CHECK (availability IN ('available','limited','unavailable')),
  contact           TEXT,                             -- FR78 outbound contact (mailto etc.)
  annotation        TEXT,                             -- the Partner's private note (FR6)
  status            TEXT NOT NULL DEFAULT 'active'
                    CHECK (status IN ('active','converted','archived')),
  member_partner_id UUID,                             -- set on bring-on-board (history)
  created_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at        TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT contractor_cards_owner_fkey
    FOREIGN KEY (collective_id, owner_partner_id) REFERENCES partners (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT contractor_cards_member_fkey
    FOREIGN KEY (collective_id, member_partner_id) REFERENCES partners (collective_id, id) ON DELETE SET NULL
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_contractor_cards_owner ON contractor_cards (owner_partner_id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_contractor_cards_collective ON contractor_cards (collective_id);
-- +goose StatementEnd
-- contractor_cards is addressed (collective_id, id) by the invitation that
-- brings a card on board (card_id FK below).
-- +goose StatementBegin
ALTER TABLE contractor_cards ADD CONSTRAINT contractor_cards_cid_id_key UNIQUE (collective_id, id);
-- +goose StatementEnd

-- 2. Project shares — which agent_acls grants a project's sharing owns (FR7).
-- Each row mirrors an agent_acls row (subject='partner:<uuid>') so closing the
-- project cascade-revokes exactly those grants (ADR-0077 §3). Re-anchors the
-- retired engagement_shares to projects (collective_id, id) per ADR-0067.
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS project_shares (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  project_id     UUID NOT NULL,
  agent_id       UUID NOT NULL,
  subject        TEXT NOT NULL,                       -- 'partner:<member_partner_id>'
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  CONSTRAINT project_shares_project_fkey
    FOREIGN KEY (collective_id, project_id) REFERENCES projects (collective_id, id) ON DELETE CASCADE,
  CONSTRAINT project_shares_agent_fkey
    FOREIGN KEY (collective_id, agent_id) REFERENCES agents (collective_id, id) ON DELETE CASCADE,
  UNIQUE (project_id, agent_id, subject)
);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE INDEX IF NOT EXISTS idx_project_shares_project ON project_shares (project_id);
-- +goose StatementEnd

-- 3. Retire the project-engagement container ----------------------------------

-- 3a. Drop engagement-scoped role assignments (the Associate membership marker
-- that auto-reverted; the durable network edge replaces it).
-- +goose StatementBegin
DELETE FROM role_assignments WHERE scope_type = 'engagement';
-- +goose StatementEnd

-- 3b. Drop the engagement.associate role and its role_permissions grants.
-- +goose StatementBegin
DELETE FROM role_permissions
  WHERE role_id IN (SELECT id FROM roles WHERE slug = 'engagement.associate' AND collective_id IS NULL);
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM roles WHERE slug = 'engagement.associate' AND collective_id IS NULL;
-- +goose StatementEnd

-- 3c. Drop the engagement permission slugs (engagement:read had no other role).
-- +goose StatementBegin
DELETE FROM role_permissions
  WHERE permission_id IN (SELECT id FROM permissions
    WHERE slug IN ('engagement:create','engagement:revoke','engagement:read'));
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM permissions WHERE slug IN ('engagement:create','engagement:revoke','engagement:read');
-- +goose StatementEnd

-- 3d. Drop the engagement tables. invitations.engagement_id FK + column go too
-- (an invite is now created FROM a card; see card_id below). engagement_shares
-- is dropped outright; its CASCADE off project_engagements is moot.
-- +goose StatementBegin
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_engagement_id_fkey;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations DROP COLUMN IF EXISTS engagement_id;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS engagement_shares;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS project_engagements;
-- +goose StatementEnd

-- 3e. The invite now carries the card it was struck from (NULL for legacy rows).
-- Acceptance links the minted member back onto the card.
-- +goose StatementBegin
ALTER TABLE invitations ADD COLUMN IF NOT EXISTS card_id UUID;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations ADD CONSTRAINT invitations_card_id_fkey
  FOREIGN KEY (collective_id, card_id) REFERENCES contractor_cards (collective_id, id) ON DELETE SET NULL;
-- +goose StatementEnd

-- 4. Network edges are associate-only going forward -------------------------
-- Contractor edges are unrepresentable in the new model (a contractor is a card,
-- not an edge to a partners row) and were dogfood data — dropped, not migrated
-- (ADR-0077). Their invitations + messages CASCADE off the edge.
-- +goose StatementBegin
DELETE FROM network_membership WHERE tier = 'contractor';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE network_membership ALTER COLUMN tier SET DEFAULT 'associate';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE network_membership DROP CONSTRAINT IF EXISTS network_membership_tier_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE network_membership ADD CONSTRAINT network_membership_tier_check CHECK (tier IN ('associate'));
-- +goose StatementEnd

-- 5. The contractor invite tier is gone — only associates are invited now.
-- Drop the invitations.tier='contractor' option. Existing contractor invites are
-- dogfood data (a contractor is now a card, not an invited identity) — dropped,
-- not migrated, like the contractor edges above.
-- +goose StatementBegin
DELETE FROM invitations WHERE tier = 'contractor';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_tier_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations ADD CONSTRAINT invitations_tier_check CHECK (tier IN ('associate'));
-- +goose StatementEnd

-- contractor_profiles is intentionally KEPT. ADR-0077 moves a *contractor's*
-- FR8 material onto contractor_cards, but contractor_profiles is the partner's
-- own self-maintained profile (/v1/partners/{username}/profile) still read by
-- consent (GDPR inventory), the network availability display, member activation
-- landing, and the web /profile page — out of scope to retire in this slice.

-- +goose Down
--
-- Reverse: recreate the retired objects. Dropped rows (contractor edges, the
-- engagement data) are not restored — they were deliberately discarded.

-- 5 + 4. Restore the contractor tier option on invitations + network_membership.
-- +goose StatementBegin
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_tier_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations ADD CONSTRAINT invitations_tier_check CHECK (tier IN ('contractor','associate'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE network_membership DROP CONSTRAINT IF EXISTS network_membership_tier_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE network_membership ADD CONSTRAINT network_membership_tier_check CHECK (tier IN ('contractor','associate'));
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE network_membership ALTER COLUMN tier SET DEFAULT 'contractor';
-- +goose StatementEnd

-- 3. Recreate the engagement container + its scope/role/slugs.
-- +goose StatementBegin
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_card_id_fkey;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations DROP COLUMN IF EXISTS card_id;
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS project_engagements (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  workspace_id   UUID NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
  name           TEXT NOT NULL,
  description    TEXT,
  status         TEXT NOT NULL DEFAULT 'active' CHECK (status IN ('active','concluded')),
  project_id     UUID REFERENCES projects(id) ON DELETE SET NULL,
  created_by     UUID NOT NULL REFERENCES partners(id),
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  concluded_at   TIMESTAMPTZ
);
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE invitations ADD COLUMN IF NOT EXISTS engagement_id UUID REFERENCES project_engagements(id);
-- +goose StatementEnd
-- +goose StatementBegin
CREATE TABLE IF NOT EXISTS engagement_shares (
  id             UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  collective_id  UUID NOT NULL REFERENCES collectives(id),
  engagement_id  UUID NOT NULL REFERENCES project_engagements(id) ON DELETE CASCADE,
  agent_id       UUID NOT NULL REFERENCES agents(id) ON DELETE CASCADE,
  subject        TEXT NOT NULL,
  created_at     TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (engagement_id, agent_id, subject)
);
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO permissions (slug, description) VALUES
  ('engagement:create', 'Open a project engagement and graduate a Contractor to Associate (FR5/FR64)'),
  ('engagement:revoke', 'Conclude an engagement and revoke its scoped access (FR77)'),
  ('engagement:read',   'View an engagement and the capabilities shared into it (FR7/FR58)')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd
-- +goose StatementBegin
INSERT INTO roles (slug, name, description, collective_id) VALUES
  ('engagement.associate', 'Associate', 'Project-scoped collaborator introduced by a Partner (FR5/FR7)', NULL)
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- 2 + 1. Drop the new tables.
-- +goose StatementBegin
DROP TABLE IF EXISTS project_shares;
-- +goose StatementEnd
-- +goose StatementBegin
DROP TABLE IF EXISTS contractor_cards;
-- +goose StatementEnd
