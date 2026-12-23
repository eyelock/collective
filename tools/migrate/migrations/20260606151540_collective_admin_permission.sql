-- +goose Up
-- ADR-0088: a real permission for the collective admin surface — de-overloads
-- billing:read, which ADR-0042 had pressed into service as the de-facto
-- "is collective admin" marker (the 2026-06-06 authorization audit, P1.4).
-- billing:read returns to meaning exactly what it says.
-- +goose StatementBegin
INSERT INTO permissions (slug, description) VALUES
  ('collective:admin', 'Access the collective admin console and collective-wide administrative reads')
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.admin' AND r.collective_id IS NULL
    AND p.slug = 'collective:admin'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions WHERE permission_id IN
  (SELECT id FROM permissions WHERE slug = 'collective:admin');
-- +goose StatementEnd
-- +goose StatementBegin
DELETE FROM permissions WHERE slug = 'collective:admin';
-- +goose StatementEnd
