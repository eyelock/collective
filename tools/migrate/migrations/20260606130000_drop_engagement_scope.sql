-- +goose Up
-- Audit P2 hygiene: ADR-0077 retired the engagement container and its
-- engagement:* vocabulary (migration 20260604163748 deleted the rows); the
-- scope CHECK kept permitting 'engagement' assignments nothing writes or
-- reads. Drop it from the vocabulary.
-- +goose StatementBegin
ALTER TABLE role_assignments DROP CONSTRAINT IF EXISTS role_assignments_scope_type_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE role_assignments ADD CONSTRAINT role_assignments_scope_type_check
  CHECK (scope_type IN ('workspace','collective','project','channel'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE role_assignments DROP CONSTRAINT IF EXISTS role_assignments_scope_type_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE role_assignments ADD CONSTRAINT role_assignments_scope_type_check
  CHECK (scope_type IN ('workspace','collective','engagement','project','channel'));
-- +goose StatementEnd
