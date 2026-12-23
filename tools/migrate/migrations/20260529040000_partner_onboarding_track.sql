-- +goose Up
ALTER TABLE partners ADD COLUMN IF NOT EXISTS onboarding_track TEXT
  CHECK (onboarding_track IN ('technical', 'non-technical'));

-- +goose Down
ALTER TABLE partners DROP COLUMN IF EXISTS onboarding_track;
