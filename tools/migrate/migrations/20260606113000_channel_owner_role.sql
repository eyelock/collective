-- +goose Up
-- channel.owner — forum ownership EXPRESSED AS RBAC (the project.owner
-- pattern): the creator is granted channel.owner at the forum's own scope at
-- mint, and every check is a channel:manage permission check (forum scope, or
-- collective scope for admins). created_by stays as audit data; it is never an
-- authorization input. Co-management later = just another assignment.

-- +goose StatementBegin
ALTER TABLE role_assignments DROP CONSTRAINT IF EXISTS role_assignments_scope_type_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE role_assignments ADD CONSTRAINT role_assignments_scope_type_check
  CHECK (scope_type IN ('workspace','collective','engagement','project','channel'));
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO roles (slug, name, description, collective_id) VALUES
  ('channel.owner', 'Forum Owner',
   'Manages one discussion forum — rename, archive, external bindings', NULL)
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'channel.owner' AND r.collective_id IS NULL
    AND p.slug = 'channel:manage'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- Backfill: every existing forum's creator becomes its channel.owner.
-- +goose StatementBegin
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT f.created_by, r.id, 'channel', f.id, f.collective_id
  FROM forums f CROSS JOIN roles r
  WHERE r.slug = 'channel.owner' AND r.collective_id IS NULL
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_assignments WHERE role_id IN
  (SELECT id FROM roles WHERE slug = 'channel.owner' AND collective_id IS NULL);
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM role_permissions WHERE role_id IN
  (SELECT id FROM roles WHERE slug = 'channel.owner' AND collective_id IS NULL);
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM roles WHERE slug = 'channel.owner' AND collective_id IS NULL;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE role_assignments DROP CONSTRAINT IF EXISTS role_assignments_scope_type_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE role_assignments ADD CONSTRAINT role_assignments_scope_type_check
  CHECK (scope_type IN ('workspace','collective','engagement','project'));
-- +goose StatementEnd
