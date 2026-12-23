-- +goose Up
-- The baseline membership role. Every Partner holds collective.member at
-- collective scope — the home for "any member may X" grants, starting with
-- channel:create (forums become self-serve; channel:manage stays admin).
-- New partner-creation paths MUST assign it (invitations_store.go does); this
-- migration backfills everyone already minted.
-- +goose StatementBegin
INSERT INTO roles (slug, name, description, collective_id) VALUES
  ('collective.member', 'Collective Member',
   'Baseline membership — held by every Partner at collective scope', NULL)
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.member' AND r.collective_id IS NULL
    AND p.slug = 'channel:create'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT p.id, r.id, 'collective', p.collective_id, p.collective_id
  FROM partners p CROSS JOIN roles r
  WHERE r.slug = 'collective.member' AND r.collective_id IS NULL
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_assignments WHERE role_id IN
  (SELECT id FROM roles WHERE slug = 'collective.member' AND collective_id IS NULL);
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM role_permissions WHERE role_id IN
  (SELECT id FROM roles WHERE slug = 'collective.member' AND collective_id IS NULL);
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM roles WHERE slug = 'collective.member' AND collective_id IS NULL;
-- +goose StatementEnd
