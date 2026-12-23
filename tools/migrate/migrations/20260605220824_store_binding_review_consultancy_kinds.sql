-- +goose Up
-- ADR-0084: store_bindings.context_kind gains 'review' and 'consultancy' — reviews
-- and consultancies become bindable Store contexts. Their parties (asker+target /
-- provider+client) are resolved by the central party resolver, so a bound store's
-- items are live-readable to the two humans on either side. Either party may bring
-- their own crates (binding stays owner-gated on the store).
--
-- The CHECK is the drop-and-recreate idiom (the constraint was last set by the
-- ADR-0082 agent-kind migration; widen it the same way).
-- +goose StatementBegin
ALTER TABLE store_bindings DROP CONSTRAINT IF EXISTS store_bindings_context_kind_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings ADD CONSTRAINT store_bindings_context_kind_check
  CHECK (context_kind IN ('collaboration','project','review','consultancy','agent'));
-- +goose StatementEnd

-- +goose Down
-- Drop any review/consultancy bindings first so the narrowed CHECK re-applies.
-- +goose StatementBegin
DELETE FROM store_bindings WHERE context_kind IN ('review','consultancy');
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings DROP CONSTRAINT IF EXISTS store_bindings_context_kind_check;
-- +goose StatementEnd
-- +goose StatementBegin
ALTER TABLE store_bindings ADD CONSTRAINT store_bindings_context_kind_check
  CHECK (context_kind IN ('collaboration','project','agent'));
-- +goose StatementEnd
