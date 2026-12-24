-- +goose Up
-- An external reference is bound once per adapter and scope type within a
-- collective. Rows that name no integration receive nothing inbound, so they
-- are left out of the index and never hold a reference.

-- A binding that names an integration of another kind than its adapter's cannot
-- deliver through it. It is kept, but no longer names an integration.
UPDATE discussion_bindings b SET partner_integration_id = NULL
FROM integrations i
WHERE i.id = b.partner_integration_id
  AND i.kind IS DISTINCT FROM CASE b.adapter_type
        WHEN 'slack' THEN 'slack' WHEN 'email' THEN 'email' WHEN 'jira' THEN 'jira'
        WHEN 'github-issues' THEN 'github' WHEN 'github-discussions' THEN 'github' END;
UPDATE task_bindings b SET partner_integration_id = NULL
FROM integrations i
WHERE i.id = b.partner_integration_id
  AND i.kind IS DISTINCT FROM CASE b.adapter_type
        WHEN 'slack' THEN 'slack' WHEN 'email' THEN 'email' WHEN 'jira' THEN 'jira'
        WHEN 'github-issues' THEN 'github' WHEN 'github-discussions' THEN 'github' END;

-- Where a reference is still bound more than once, one binding is kept: a
-- collective-owned integration's before a personal one's, then the oldest.
DELETE FROM discussion_bindings WHERE id IN (
  SELECT id FROM (
    SELECT b.id, row_number() OVER (
             PARTITION BY b.collective_id, b.scope_type, b.adapter_type, b.external_ref
             ORDER BY (i.owner_scope = 'collective') DESC, b.created_at, b.id) AS n
    FROM discussion_bindings b JOIN integrations i ON i.id = b.partner_integration_id
  ) ranked WHERE n > 1);
DELETE FROM task_bindings WHERE id IN (
  SELECT id FROM (
    SELECT b.id, row_number() OVER (
             PARTITION BY b.collective_id, b.adapter_type, b.external_ref
             ORDER BY (i.owner_scope = 'collective') DESC, b.created_at, b.id) AS n
    FROM task_bindings b JOIN integrations i ON i.id = b.partner_integration_id
  ) ranked WHERE n > 1);

CREATE UNIQUE INDEX discussion_bindings_external_ref_key
  ON discussion_bindings (collective_id, scope_type, adapter_type, external_ref)
  WHERE partner_integration_id IS NOT NULL;
CREATE UNIQUE INDEX task_bindings_external_ref_key
  ON task_bindings (collective_id, adapter_type, external_ref)
  WHERE partner_integration_id IS NOT NULL;

-- +goose Down
DROP INDEX IF EXISTS discussion_bindings_external_ref_key;
DROP INDEX IF EXISTS task_bindings_external_ref_key;
