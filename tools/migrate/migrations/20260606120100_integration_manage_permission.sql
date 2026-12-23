-- +goose Up
-- ADR-0086: a real permission for managing collective-owned integrations —
-- replaces the gateway's local-SQL 'is collective.admin' check (the ADR-0015/
-- 0037 drift flagged by the 2026-06-06 authorization audit).
-- +goose StatementBegin
INSERT INTO permissions (slug, description) VALUES
  ('integration:manage', 'Register, test, and remove collective-owned integration instances')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND p.slug = 'integration:manage'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions WHERE permission_id IN
  (SELECT id FROM permissions WHERE slug = 'integration:manage');
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM permissions WHERE slug = 'integration:manage';
-- +goose StatementEnd
