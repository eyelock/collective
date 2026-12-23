-- Collective-direct Partner invites (ADR-0120). The membership on-ramp gains a
-- third lane: a collective admin invites a full Partner directly — card-less and
-- workspace-less at invite time (the act is collective-level, not personal), so
-- it creates no introducer edge. Two schema relaxations on `invitations`:
--   1. allow tier='partner' (the live constraint is 'associate'-only after the
--      ADR-0077 migration 20260604163748 — 'contractor' was already retired).
--   2. workspace_id becomes nullable (a collective invite has no originating
--      workspace; card_id is already nullable from ADR-0077).

-- +goose Up
-- +goose StatementBegin
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_tier_check;
ALTER TABLE invitations ADD CONSTRAINT invitations_tier_check CHECK (tier IN ('associate','partner'));
ALTER TABLE invitations ALTER COLUMN workspace_id DROP NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
-- Re-impose NOT NULL only if no collective (workspace-less) invites exist; a
-- partner invite has workspace_id NULL and cannot be represented in the old
-- shape, so a down-migration with live partner invites would fail here — that is
-- the correct, loud behaviour (don't silently drop rows the old model can't hold).
ALTER TABLE invitations ALTER COLUMN workspace_id SET NOT NULL;
ALTER TABLE invitations DROP CONSTRAINT IF EXISTS invitations_tier_check;
ALTER TABLE invitations ADD CONSTRAINT invitations_tier_check CHECK (tier IN ('associate'));
-- +goose StatementEnd
