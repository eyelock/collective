-- Invitee email on invitations (ADR-0120 amendment). A collective-direct Partner
-- invite now carries the invitee's email, supplied by the admin at invite time:
-- acceptance creates a real Keycloak user (which requires an email), so the
-- invitee logs in via normal OIDC instead of a member-session token. Nullable —
-- pre-existing rows have none, and the associate (card) lane can derive it from
-- the card contact.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE invitations ADD COLUMN IF NOT EXISTS invitee_email TEXT;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE invitations DROP COLUMN IF EXISTS invitee_email;
-- +goose StatementEnd
