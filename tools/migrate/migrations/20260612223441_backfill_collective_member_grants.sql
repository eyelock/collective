-- +goose Up
-- Re-run of the 20260606101600 collective.member backfill (#217 sweep).
--
-- That migration backfilled the grant for every partner existing on
-- 2026-06-06 and required every partner-creation path to assign it going
-- forward. provision-partner direct mode (added later) missed the grant, so
-- partners it created since (wren in dev, c1's first owner in prod) hold no
-- collective.member — no channel:create, none of the member-level grants.
-- The tool is fixed in the same change as this migration; this re-backfill
-- catches the rows minted in the gap. Idempotent: the
-- (partner_id, role_id, scope_type, scope_id) unique key arbitrates.
-- +goose StatementBegin
INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
  SELECT p.id, r.id, 'collective', p.collective_id, p.collective_id
  FROM partners p CROSS JOIN roles r
  WHERE r.slug = 'collective.member' AND r.collective_id IS NULL
ON CONFLICT DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- No-op: the grants this inserted are indistinguishable from ones the
-- partner-birth paths made, and removing collective.member from live
-- partners would strip baseline membership. (20260606101600's own Down
-- removes the role wholesale if a full unwind is ever needed.)
-- +goose StatementBegin
SELECT 1;
-- +goose StatementEnd
