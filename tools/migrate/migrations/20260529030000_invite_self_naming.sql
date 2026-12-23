-- +goose Up
-- FR72 reshape (ADR-0069): the invitee supplies their own username + display
-- name at activation, so a Partner's invite no longer pre-names them.
-- invitee_username becomes nullable; it is filled in on accept.
ALTER TABLE invitations ALTER COLUMN invitee_username DROP NOT NULL;

-- +goose Down
-- Best-effort reverse: backfill any NULLs before restoring the constraint.
UPDATE invitations SET invitee_username = '' WHERE invitee_username IS NULL;
ALTER TABLE invitations ALTER COLUMN invitee_username SET NOT NULL;
