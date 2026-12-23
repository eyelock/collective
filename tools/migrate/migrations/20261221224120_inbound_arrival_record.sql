-- +goose Up
-- What an inbound row arrived through (ADR-0093, ADR-0135). A row that arrived
-- through a personal integration maps its external handle to that
-- integration's owner and to nobody else. The columns carry no foreign key so
-- the record survives a rebind and the integration's deletion.
ALTER TABLE ticket_comments
    ADD COLUMN inbound_adapter        TEXT,
    ADD COLUMN inbound_integration_id UUID,
    ADD COLUMN inbound_personal       BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN inbound_owner_id       UUID;
ALTER TABLE discussion_messages
    ADD COLUMN inbound_integration_id UUID,
    ADD COLUMN inbound_personal       BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN inbound_owner_id       UUID;
ALTER TABLE discussions
    ADD COLUMN inbound_integration_id UUID,
    ADD COLUMN inbound_personal       BOOLEAN NOT NULL DEFAULT false,
    ADD COLUMN inbound_owner_id       UUID;

-- Rows already stored as external authors in a scope bound to a personal
-- integration: what they arrived through is unknown, so they are never mapped
-- (no owner). All other rows resolve as before.
UPDATE ticket_comments c SET inbound_personal = true
WHERE c.author_external IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM task_bindings b
    JOIN integrations i ON i.id = b.partner_integration_id
    WHERE b.ticket_id = c.ticket_id AND i.owner_scope = 'partner');

-- A discussion's scope is its own bindings and its forum's.
UPDATE discussion_messages m SET inbound_personal = true
FROM discussions d
WHERE d.id = m.discussion_id
  AND m.author_external IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM discussion_bindings b
    JOIN integrations i ON i.id = b.partner_integration_id
    WHERE i.owner_scope = 'partner'
      AND ((b.scope_type = 'discussion' AND b.scope_id = d.id)
        OR (b.scope_type = 'forum' AND b.scope_id = d.forum_id)));

UPDATE discussions d SET inbound_personal = true
WHERE d.started_by_external IS NOT NULL
  AND EXISTS (
    SELECT 1 FROM discussion_bindings b
    JOIN integrations i ON i.id = b.partner_integration_id
    WHERE i.owner_scope = 'partner'
      AND ((b.scope_type = 'discussion' AND b.scope_id = d.id)
        OR (b.scope_type = 'forum' AND b.scope_id = d.forum_id)));

-- +goose Down
ALTER TABLE discussions
    DROP COLUMN inbound_owner_id,
    DROP COLUMN inbound_personal,
    DROP COLUMN inbound_integration_id;
ALTER TABLE discussion_messages
    DROP COLUMN inbound_owner_id,
    DROP COLUMN inbound_personal,
    DROP COLUMN inbound_integration_id;
ALTER TABLE ticket_comments
    DROP COLUMN inbound_owner_id,
    DROP COLUMN inbound_personal,
    DROP COLUMN inbound_integration_id,
    DROP COLUMN inbound_adapter;
