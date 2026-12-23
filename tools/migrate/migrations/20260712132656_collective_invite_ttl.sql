-- +goose Up
-- Configurable partner-invite expiry (a collective-level knob, mirroring
-- live_poll_seconds): default matches the previous hardcoded defaultInviteTTL
-- of 7 days.
ALTER TABLE collectives ADD COLUMN IF NOT EXISTS partner_invite_ttl_hours INT NOT NULL DEFAULT 168
  CHECK (partner_invite_ttl_hours BETWEEN 1 AND 8760);

-- +goose Down
ALTER TABLE collectives DROP COLUMN IF EXISTS partner_invite_ttl_hours;
