-- +goose Up
-- Broadens billing:read to collective.member (#327). GET /v1/distribution
-- gated on billing:read, which only collective.admin held — so every
-- non-admin Partner got the same generic "not available" holding state
-- regardless of whether usage data existed, since web can't tell "endpoint
-- not deployed" apart from "you're not authorized" (both 403/non-200 the
-- same way). handlers_costs.go's header comment and TestHandleCosts_
-- nonAdminPrivacy already assumed every Partner could read the shared
-- collective totals — this migration makes that true. billing:configure
-- (the policy editor) stays collective.admin-only; only the read permission
-- moves.
-- +goose StatementBegin
INSERT INTO role_permissions (role_id, permission_id)
  SELECT r.id, p.id
  FROM roles r CROSS JOIN permissions p
  WHERE r.slug = 'collective.member' AND r.collective_id IS NULL
    AND p.slug = 'billing:read'
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM role_permissions WHERE role_id IN
  (SELECT id FROM roles WHERE slug = 'collective.member' AND collective_id IS NULL)
  AND permission_id IN
  (SELECT id FROM permissions WHERE slug = 'billing:read');
-- +goose StatementEnd
