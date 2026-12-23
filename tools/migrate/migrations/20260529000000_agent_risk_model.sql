-- +goose Up
ALTER TABLE agents ADD COLUMN IF NOT EXISTS risk_level TEXT
  CHECK (risk_level IN ('low', 'medium', 'high', 'critical'));
ALTER TABLE agents ADD COLUMN IF NOT EXISTS preferred_model TEXT;

-- +goose Down
ALTER TABLE agents DROP COLUMN IF EXISTS preferred_model;
ALTER TABLE agents DROP COLUMN IF EXISTS risk_level;
