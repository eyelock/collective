-- +goose Up
-- ADR-0162 S2: the FR8 migration seam. Contractor cards (ADR-0077) carried a
-- freetext-shaped availability enum with nowhere for a real schedule to live;
-- once a card is brought on board the person has a real partner identity and
-- an availability_windows/schedule_settings row (S1) to render instead.
-- Remove, don't retire (house rule) — the column goes, not just the reads.
-- +goose StatementBegin
ALTER TABLE contractor_cards DROP COLUMN IF EXISTS availability;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE contractor_cards ADD COLUMN availability TEXT NOT NULL DEFAULT 'unavailable'
  CHECK (availability IN ('available','limited','unavailable'));
-- +goose StatementEnd
