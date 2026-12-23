-- +goose Up
-- FR69: Partners can control their profile visibility.
ALTER TABLE partners ADD COLUMN IF NOT EXISTS profile_visibility TEXT
  NOT NULL DEFAULT 'collective'
  CHECK (profile_visibility IN ('public', 'collective', 'private'));

-- FR71: Public-facing collective capability profile.
ALTER TABLE collectives ADD COLUMN IF NOT EXISTS public_profile_enabled BOOLEAN NOT NULL DEFAULT false;
ALTER TABLE collectives ADD COLUMN IF NOT EXISTS public_tagline TEXT;

-- +goose Down
ALTER TABLE partners DROP COLUMN IF EXISTS profile_visibility;
ALTER TABLE collectives DROP COLUMN IF EXISTS public_tagline;
ALTER TABLE collectives DROP COLUMN IF EXISTS public_profile_enabled;
