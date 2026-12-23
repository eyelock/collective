-- +goose Up
-- ADR-0079 third backend: s3 (S3-compatible object storage, partner-brings-bucket).
-- The stores.backend CHECK gains 's3'; the partner_integrations adapter_type for an
-- s3 store is validated in the gateway app layer (validPartnerAdapters), mirroring
-- how slack/github/jira kinds are constrained — no DB CHECK on adapter_type exists.
--
-- s3 items mirror github-repo's byte model: bytes live in the partner's bucket, not
-- in Collective. content_encrypted/content_iv stay NULL; backend_key is the object
-- key (prefix + filename). The existing store_items shape CHECK already permits a
-- file row with no native bytes, so no item-table change is needed.
-- +goose StatementBegin
ALTER TABLE stores DROP CONSTRAINT IF EXISTS stores_backend_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE stores ADD CONSTRAINT stores_backend_check
  CHECK (backend IN ('native','github-repo','s3'));
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE stores DROP CONSTRAINT IF EXISTS stores_backend_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE stores ADD CONSTRAINT stores_backend_check
  CHECK (backend IN ('native','github-repo'));
-- +goose StatementEnd
