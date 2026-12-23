-- Enable pgvector (#991, RAG wave 1). The `vector` extension ships in the dev
-- image (pgvector/pgvector:pg16) and the production image
-- (infra/prod/postgres/Dockerfile, postgresql-16-pgvector).
--
-- PRODUCTION: deploy the new postgres image BEFORE this migration runs, and
-- take a pgBackRest backup first, or `CREATE EXTENSION` fails on a box whose
-- image lacks the extension files. See docs/runbooks/change/deploy-and-rollback.md.

-- +goose Up
-- +goose StatementBegin
CREATE EXTENSION IF NOT EXISTS vector;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP EXTENSION IF EXISTS vector;
-- +goose StatementEnd
