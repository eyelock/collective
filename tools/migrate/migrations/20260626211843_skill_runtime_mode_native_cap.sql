-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0137 — Runtime skill injection: per-skill runtime_mode + the RBAC
-- collective cap (skill:set-native). S2a ships the Sovereign path; the column
-- and the slug land now so the resolution + future Native path build on them.
------------------------------------------------------------------------------

-- runtime_mode is the Partner's CHOSEN mode (intent), never a pre-resolved
-- value: the EFFECTIVE mode is resolved live at run-prep (chosen, capped by the
-- owner's skill:set-native grant → fail-closed to sovereign). Default sovereign
-- (vendor-neutral, the safe-by-default mode). Native injection is a later slice.
ALTER TABLE skills
  ADD COLUMN runtime_mode TEXT NOT NULL DEFAULT 'sovereign'
    CHECK (runtime_mode IN ('sovereign', 'native'));

-- The collective cap is RBAC, not bespoke policy (ADR-0015): a permission slug.
-- A "Sovereign-only" collective is one whose Partner-owning role does not grant
-- it. Granted to workspace.owner by default (Native permitted unless a collective
-- opts out via a collective-scoped role override — see SetCollectiveNativeAllowed).
INSERT INTO permissions (slug, description) VALUES
  ('skill:set-native', 'Choose Native runtime mode for a skill (upload to the agent''s LLM vendor)')
ON CONFLICT (slug) DO NOTHING;

INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.collective_id IS NULL
    AND r.slug IN ('workspace.owner', 'workspace.co_admin')
    AND p.slug = 'skill:set-native'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions WHERE permission_id IN
  (SELECT id FROM permissions WHERE slug = 'skill:set-native');
DELETE FROM permissions WHERE slug = 'skill:set-native';
ALTER TABLE skills DROP COLUMN IF EXISTS runtime_mode;
-- +goose StatementEnd
