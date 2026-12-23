-- +goose Up
-- +goose StatementBegin
ALTER TABLE partners ADD COLUMN deactivated_at TIMESTAMPTZ;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE partners DROP COLUMN deactivated_at;
-- +goose StatementEnd
