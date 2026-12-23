-- +goose Up
-- motd_forum_id: every collective may designate one forum as its message-of-the-day
-- channel — the official platform voice for release notes and system announcements.
-- Provisioning creates the forum and sets this pointer; admins may change it in-app.
-- NULL = no MOTD forum configured (gateway release-announce skips this collective).
ALTER TABLE collectives ADD COLUMN IF NOT EXISTS
    motd_forum_id UUID REFERENCES forums(id);
