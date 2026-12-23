-- +goose Up
-- Forum owners can restrict who may open new discussion threads. When true,
-- only the forum owner (channel.owner role) or a collective admin (channel:manage
-- at collective scope) may call POST /v1/forums/{id}/discussions. Replies via
-- POST /v1/discussions/{id}/messages remain open to all members.
ALTER TABLE forums ADD COLUMN IF NOT EXISTS
    discussions_restricted BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE forums DROP COLUMN IF EXISTS discussions_restricted;
