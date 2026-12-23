-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0159 slice 2 (§3-§5, issue #503) — hot-skill routing candidates, the
-- cost-bearer knob, and the per-candidate sweep spend cap.
--
--   * skill_routing_candidates — one live row per (skill, collective): the
--     trailing-window volume/cost evidence, the projected saving vs the
--     sweep's estimated cost, the candidate models a sweep would prove, and
--     the state machine the detection job + consent flow drive:
--       queued     -- trigger cleared, row (re)computed, not yet surfaced
--       suggested  -- sweep quote surfaced to the bearer-policy approver
--       sweeping   -- accepted; Silver runs pinned per candidate model in flight
--       proven     -- a sweep result cleared the skill's routable bar (R1's
--                     derivation); a ROUTING suggestion (distinct from the
--                     sweep accept) is now live
--       accepted   -- the routing suggestion was accepted; skills.routing_fidelity
--                     flipped to pre_classify against this row's proven eval
--       dismissed  -- declined at either suggestion moment; dismissed_until is
--                     the cool-off before the detection job reconsiders it
--       stale      -- an ACCEPTED dial's evidence stopped holding (R1's live
--                     derivation went dark); this job made that visible and
--                     wrote the reversion (§4 — no dangling consent)
--     UNIQUE(skill_id, collective_id) is live-row semantics: one row tracks
--     one skill's candidacy at a time, overwritten/reset by every re-run
--     rather than accumulating history (the eval history itself already
--     lives in skill_evals; this table is a status projection, not a ledger).
--
--   * collective_eval_settings gains the §5 cost-bearer knob + the per-candidate
--     sweep cap (ratified 2026-07-06, defaults to $5): who must accept a
--     sweep's real spend before a dollar is burned.
------------------------------------------------------------------------------
ALTER TABLE collective_eval_settings
  ADD COLUMN IF NOT EXISTS routing_sweep_bearer TEXT NOT NULL DEFAULT 'platform'
    CHECK (routing_sweep_bearer IN ('platform', 'collective', 'partner_confirm'));
ALTER TABLE collective_eval_settings
  ADD COLUMN IF NOT EXISTS routing_sweep_cap_cents INTEGER NOT NULL DEFAULT 500
    CHECK (routing_sweep_cap_cents >= 0);

CREATE TABLE IF NOT EXISTS skill_routing_candidates (
  id                        UUID PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id                  UUID NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
  collective_id             UUID NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  window_calls              BIGINT NOT NULL DEFAULT 0,
  window_cost               NUMERIC(14,6) NOT NULL DEFAULT 0,
  current_vendor            TEXT NOT NULL DEFAULT '',
  current_model             TEXT NOT NULL DEFAULT '',
  cheapest_vendor           TEXT NOT NULL DEFAULT '',
  cheapest_model            TEXT NOT NULL DEFAULT '',
  cheapest_price_ratio      DOUBLE PRECISION NOT NULL DEFAULT 1,
  projected_monthly_saving  NUMERIC(14,6) NOT NULL DEFAULT 0,
  sweep_cost_est            NUMERIC(14,6) NOT NULL DEFAULT 0,
  candidate_models          JSONB NOT NULL DEFAULT '[]',
  status                    TEXT NOT NULL DEFAULT 'queued'
    CHECK (status IN ('queued', 'suggested', 'sweeping', 'proven', 'accepted', 'dismissed', 'stale')),
  sweep_started_at          TIMESTAMPTZ,
  sweep_runs_total          INTEGER NOT NULL DEFAULT 0,
  sweep_runs_done           INTEGER NOT NULL DEFAULT 0,
  proven_eval_id            UUID REFERENCES skill_evals(id) ON DELETE SET NULL,
  proven_vendor             TEXT,
  proven_model              TEXT,
  dismissed_until           TIMESTAMPTZ,
  accepted_by               UUID REFERENCES partners(id) ON DELETE SET NULL,
  accepted_at               TIMESTAMPTZ,
  created_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
  updated_at                TIMESTAMPTZ NOT NULL DEFAULT now(),
  UNIQUE (skill_id, collective_id)
);

CREATE INDEX IF NOT EXISTS idx_routing_candidates_status ON skill_routing_candidates (collective_id, status);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_routing_candidates;
ALTER TABLE collective_eval_settings DROP COLUMN IF EXISTS routing_sweep_cap_cents;
ALTER TABLE collective_eval_settings DROP COLUMN IF EXISTS routing_sweep_bearer;
-- +goose StatementEnd
