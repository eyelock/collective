-- +goose Up
-- ADR-0085: the store→skill binding rung — the PACKAGING grain. store_bindings.context_kind
-- gains 'skill' (joining 'collaboration','project','agent'). A skill binding ships the
-- store's items in every YNH bundle that carries the skill, under skills/<name>/references/
-- (flat — the store name never appears in bundle paths; provenance is the binding record).
-- The 'agent' kind survives but narrows to the RUNTIME grain (material live to the agent at
-- runtime) — ADR-0085 supersedes the bundle-placement portion of 0082, not the binding.
--
-- The CHECK is the drop-and-recreate idiom (the s3 backend / agent-kind precedent).
-- COMPOSITION: the parallel ADR-0084 slice landed FIRST on develop, recreating the CHECK as
-- ('collaboration','project','review','consultancy','agent') in migration 20260605220824.
-- This migration is timestamped later, so goose applies it LAST and its CHECK is the final
-- word — it therefore lists ALL kinds (the four from 0084's predecessors + review/consultancy
-- + skill). The Up is verified against the landed 20260605220824 file.
-- +goose StatementBegin
ALTER TABLE store_bindings DROP CONSTRAINT IF EXISTS store_bindings_context_kind_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings ADD CONSTRAINT store_bindings_context_kind_check
  CHECK (context_kind IN ('collaboration','project','review','consultancy','agent','skill'));
-- +goose StatementEnd

-- +goose Down
-- Drop any skill bindings first, then restore the CHECK to ADR-0084's set (the state this
-- migration found — review/consultancy/agent already present, only skill added here).
-- +goose StatementBegin
DELETE FROM store_bindings WHERE context_kind = 'skill';
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings DROP CONSTRAINT IF EXISTS store_bindings_context_kind_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings ADD CONSTRAINT store_bindings_context_kind_check
  CHECK (context_kind IN ('collaboration','project','review','consultancy','agent'));
-- +goose StatementEnd
