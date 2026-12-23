-- +goose Up
-- Marks a forum as an announcements channel. Announcement forums surface in the
-- per-user "new since you last visited" check and accept automated release posts.
-- Only the forum owner / collective admin can post new discussions (typically
-- combined with discussions_restricted=true). Replies remain open to all members.
ALTER TABLE forums ADD COLUMN IF NOT EXISTS
    is_announcement BOOLEAN NOT NULL DEFAULT false;

-- +goose Down
ALTER TABLE forums DROP COLUMN IF EXISTS is_announcement;
