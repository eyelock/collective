-- +goose Up
-- Generalize adapter_outbound_log so it can track BOTH discussion messages
-- AND ticket comments (ADR-0066 §2.8 echo suppression). The original FK
-- to discussion_messages was too narrow — for ticket-comment echo suppression
-- (GitHub Issues), the spine row is a ticket_comments row, not a
-- discussion_messages row. The column stays semantically "the spine record
-- id" but is no longer a referential constraint.

-- +goose StatementBegin
ALTER TABLE adapter_outbound_log
  DROP CONSTRAINT IF EXISTS adapter_outbound_log_spine_message_id_fkey;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Before re-adding the discussion_messages FK, clean out any rows whose
-- spine_message_id points at a ticket_comments row (or anything else) —
-- they exist because this migration relaxed the FK to allow them.
DELETE FROM adapter_outbound_log
WHERE spine_message_id NOT IN (SELECT id FROM discussion_messages);

ALTER TABLE adapter_outbound_log
  ADD CONSTRAINT adapter_outbound_log_spine_message_id_fkey
  FOREIGN KEY (spine_message_id) REFERENCES discussion_messages(id);
-- +goose StatementEnd
