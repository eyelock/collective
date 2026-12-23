-- +goose Up
-- An external reference is bound once per adapter and scope type within a
-- collective. Rows that name no integration receive nothing inbound, so they
-- are left out of the index and never hold a reference.
-- Where a reference was bound more than once, the oldest binding is kept.
DELETE FROM discussion_bindings b USING discussion_bindings k
WHERE b.collective_id = k.collective_id AND b.scope_type = k.scope_type
  AND b.adapter_type = k.adapter_type AND b.external_ref = k.external_ref
  AND b.partner_integration_id IS NOT NULL AND k.partner_integration_id IS NOT NULL
  AND (k.created_at, k.id) < (b.created_at, b.id);
DELETE FROM task_bindings b USING task_bindings k
WHERE b.collective_id = k.collective_id
  AND b.adapter_type = k.adapter_type AND b.external_ref = k.external_ref
  AND b.partner_integration_id IS NOT NULL AND k.partner_integration_id IS NOT NULL
  AND (k.created_at, k.id) < (b.created_at, b.id);

CREATE UNIQUE INDEX discussion_bindings_external_ref_key
  ON discussion_bindings (collective_id, scope_type, adapter_type, external_ref)
  WHERE partner_integration_id IS NOT NULL;
CREATE UNIQUE INDEX task_bindings_external_ref_key
  ON task_bindings (collective_id, adapter_type, external_ref)
  WHERE partner_integration_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS discussion_bindings_external_ref_key;
DROP INDEX IF EXISTS task_bindings_external_ref_key;
