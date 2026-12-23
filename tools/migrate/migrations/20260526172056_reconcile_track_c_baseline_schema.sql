-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- Reconcile Track C compliance schema that was added by EDITING the baseline.
--
-- The FR74 (agent withdrawal) and FR75 (consent) work added columns + a table
-- directly to 00001_baseline.sql instead of shipping new migrations. goose never
-- re-runs the baseline, so any database created BEFORE those edits (every shared
-- dev DB, and any deployed env) is missing this schema — and the registry now
-- queries agents.withdrawn_at, so reads 500 until it exists.
--
-- This forward migration adds exactly what those baseline edits introduced, all
-- idempotent (IF NOT EXISTS): a no-op on a fresh DB created from the edited
-- baseline, and the catch-up on a pre-edit DB. Keep in lock-step with the
-- baseline's agents.withdrawn_at / interactions.is_historical / consent_preferences.
------------------------------------------------------------------------------

ALTER TABLE agents       ADD COLUMN IF NOT EXISTS withdrawn_at  TIMESTAMPTZ;
ALTER TABLE interactions ADD COLUMN IF NOT EXISTS is_historical BOOLEAN NOT NULL DEFAULT false;

CREATE TABLE IF NOT EXISTS consent_preferences (
  id               UUID         PRIMARY KEY DEFAULT gen_random_uuid(),
  partner_id       UUID         NOT NULL REFERENCES partners(id) ON DELETE CASCADE,
  collective_id    UUID         NOT NULL REFERENCES collectives(id),
  processing_basis TEXT         NOT NULL CHECK (processing_basis IN ('analytics', 'training')),
  granted          BOOLEAN      NOT NULL DEFAULT true,
  recorded_at      TIMESTAMPTZ  NOT NULL DEFAULT now(),
  UNIQUE (partner_id, processing_basis)
);

CREATE INDEX IF NOT EXISTS idx_consent_preferences_partner
  ON consent_preferences (partner_id, collective_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Irreversible by design: the baseline (on a fresh DB) also defines this schema,
-- so dropping it on `down` would diverge from the baseline. No-op.
SELECT 1;
-- +goose StatementEnd
