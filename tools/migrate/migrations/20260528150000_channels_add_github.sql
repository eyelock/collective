-- +goose Up
-- Add 'github' to the channel_type CHECK constraint so a Partner can enrol
-- their GitHub login as an external identity (Slice D of the binding
-- management plan). The notifier doesn't deliver to GitHub — this type is
-- purely an identity-mapping marker so inbound webhook events from
-- adapters/github-issues can be attributed to a Collective Partner.

-- +goose StatementBegin
ALTER TABLE channels DROP CONSTRAINT IF EXISTS channels_channel_type_check;
ALTER TABLE channels ADD CONSTRAINT channels_channel_type_check
  CHECK (channel_type IN ('email', 'slack', 'web', 'github'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM channels WHERE channel_type = 'github';
ALTER TABLE channels DROP CONSTRAINT IF EXISTS channels_channel_type_check;
ALTER TABLE channels ADD CONSTRAINT channels_channel_type_check
  CHECK (channel_type IN ('email', 'slack', 'web'));
-- +goose StatementEnd
