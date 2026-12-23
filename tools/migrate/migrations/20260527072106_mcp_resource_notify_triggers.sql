-- +goose Up
-- Postgres NOTIFY triggers for MCP resource subscriptions (ADR-0065).
--
-- Each trigger fires NOTIFY mcp_resource_updated with a minimal JSONB payload
-- identifying the affected partner and resource type. The collective-mcp HTTP
-- adapter listens on this channel and fans out notifications/resources/updated
-- to subscribed MCP sessions.

-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mcp_notify_notification_insert()
RETURNS TRIGGER AS $$
BEGIN
  PERFORM pg_notify(
    'mcp_resource_updated',
    json_build_object(
      'type',       'notification',
      'partner_id', NEW.recipient_partner
    )::text
  );
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER mcp_notify_on_notification
AFTER INSERT ON notifications
FOR EACH ROW EXECUTE FUNCTION mcp_notify_notification_insert();

-- questions.target_partner is the inbox owner
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mcp_notify_question_insert()
RETURNS TRIGGER AS $$
BEGIN
  PERFORM pg_notify(
    'mcp_resource_updated',
    json_build_object(
      'type',       'inbox',
      'partner_id', NEW.target_partner
    )::text
  );
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER mcp_notify_on_question
AFTER INSERT ON questions
FOR EACH ROW EXECUTE FUNCTION mcp_notify_question_insert();

-- pending_interactions.owner_partner is the agent owner receiving the request
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mcp_notify_pending_interaction_insert()
RETURNS TRIGGER AS $$
BEGIN
  PERFORM pg_notify(
    'mcp_resource_updated',
    json_build_object(
      'type',       'request',
      'partner_id', NEW.owner_partner
    )::text
  );
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER mcp_notify_on_pending_interaction
AFTER INSERT ON pending_interactions
FOR EACH ROW EXECUTE FUNCTION mcp_notify_pending_interaction_insert();

-- discussion_messages.discussion_id identifies the discussion (thread) that changed.
-- No partner_id needed — the HTTP adapter fans out to all active sessions; clients
-- subscribed to that discussion URI react, others silently discard the notification.
-- +goose StatementBegin
CREATE OR REPLACE FUNCTION mcp_notify_discussion_message_insert()
RETURNS TRIGGER AS $$
BEGIN
  PERFORM pg_notify(
    'mcp_resource_updated',
    json_build_object(
      'type',          'discussion_message',
      'discussion_id', NEW.discussion_id::text
    )::text
  );
  RETURN NEW;
END;
$$ LANGUAGE plpgsql;
-- +goose StatementEnd

CREATE TRIGGER mcp_notify_on_discussion_message
AFTER INSERT ON discussion_messages
FOR EACH ROW EXECUTE FUNCTION mcp_notify_discussion_message_insert();

-- +goose Down
DROP TRIGGER IF EXISTS mcp_notify_on_discussion_message ON discussion_messages;
DROP FUNCTION IF EXISTS mcp_notify_discussion_message_insert();

DROP TRIGGER IF EXISTS mcp_notify_on_pending_interaction ON pending_interactions;
DROP FUNCTION IF EXISTS mcp_notify_pending_interaction_insert();

DROP TRIGGER IF EXISTS mcp_notify_on_question ON questions;
DROP FUNCTION IF EXISTS mcp_notify_question_insert();

DROP TRIGGER IF EXISTS mcp_notify_on_notification ON notifications;
DROP FUNCTION IF EXISTS mcp_notify_notification_insert();
