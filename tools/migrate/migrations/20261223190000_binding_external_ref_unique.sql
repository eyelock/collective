-- +goose Up
-- A reference to one thread or issue, and a forum binding's reference, is bound
-- once per adapter and scope type within a collective. A ticket or discussion
-- binding that names a container (a repository, project, channel, category or
-- address) is still waiting for its thread, and several may wait on the same
-- one. Rows that name no integration receive nothing inbound, so they are left
-- out of the index and never hold a reference.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION binding_ref_is_thread(adapter_type text, external_ref text)
RETURNS boolean LANGUAGE sql IMMUTABLE AS $$
  SELECT CASE adapter_type
    WHEN 'slack' THEN external_ref ~ '^[^:]+:.+$'                      -- channel:ts
    WHEN 'email' THEN external_ref ~ '^<.*>:.+$'                       -- <message id>:address
    WHEN 'jira' THEN external_ref ~ '^[A-Za-z][A-Za-z0-9_]*-[0-9]+$'   -- PROJECT-N
    WHEN 'github-issues' THEN external_ref ~ '^[^/#]+/[^/#]+/[1-9][0-9]*$'
    WHEN 'github-discussions' THEN external_ref ~ '^[^/#]+/[^/#]+/[1-9][0-9]*$'
    ELSE false
  END
$$;
-- +goose StatementEnd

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
    WHERE b.scope_type = 'forum' OR binding_ref_is_thread(b.adapter_type, b.external_ref)
  ) ranked WHERE n > 1);
DELETE FROM task_bindings WHERE id IN (
  SELECT id FROM (
    SELECT b.id, row_number() OVER (
             PARTITION BY b.collective_id, b.adapter_type, b.external_ref
             ORDER BY (i.owner_scope = 'collective') DESC, b.created_at, b.id) AS n
    FROM task_bindings b JOIN integrations i ON i.id = b.partner_integration_id
    WHERE binding_ref_is_thread(b.adapter_type, b.external_ref)
  ) ranked WHERE n > 1);

CREATE UNIQUE INDEX discussion_bindings_external_ref_key
  ON discussion_bindings (collective_id, scope_type, adapter_type, external_ref)
  WHERE partner_integration_id IS NOT NULL
    AND (scope_type = 'forum' OR binding_ref_is_thread(adapter_type, external_ref));
CREATE UNIQUE INDEX task_bindings_external_ref_key
  ON task_bindings (collective_id, adapter_type, external_ref)
  WHERE partner_integration_id IS NOT NULL AND binding_ref_is_thread(adapter_type, external_ref);

-- +goose Down
DROP INDEX IF EXISTS discussion_bindings_external_ref_key;
DROP INDEX IF EXISTS task_bindings_external_ref_key;
DROP FUNCTION IF EXISTS binding_ref_is_thread(text, text);
