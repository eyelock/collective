-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0159 slice 1 (option (a), issue #500) — the per-skill routing dial +
-- its consent metadata, and the dispatch-trace columns the tripwire clause
-- requires.
--
--   * skills.routing_fidelity  — the dial itself (ADR-0159 §1). 'static'
--     (default, today's behaviour) or 'pre_classify'. No 'cascade' value in
--     v0.9 (ratified: out of scope, #443 build plan).
--   * skills.routing_accepted_by/_at/routing_eval_id — consent metadata
--     (ADR-0159 §4): who accepted the dial, when, and the skill_evals row
--     that was the evidence AT ACCEPTANCE TIME. Soft ref (ON DELETE SET
--     NULL) — losing the evidence row must not corrupt the skill; the live
--     derivation re-checks freshness on every resolution regardless (§4's
--     re-consent-by-silence mechanism). The consent-GRANTING UX is a later
--     slice (R2, #503); this slice only reads these columns (tests set them
--     via SQL).
--   * llm_usage.routed_skill_id/routing_eval_id/routing_dial — the dispatch
--     trace (ADR-0159 tripwire clause): stamped ONLY when the skill-routing
--     resolver tier actually chose the model for a dispatch. NULL on every
--     non-routed row — zero behaviour/shape change for the pre-routing path.
------------------------------------------------------------------------------
ALTER TABLE skills
  ADD COLUMN IF NOT EXISTS routing_fidelity TEXT NOT NULL DEFAULT 'static'
    CHECK (routing_fidelity IN ('static', 'pre_classify'));

ALTER TABLE skills ADD COLUMN IF NOT EXISTS routing_accepted_by UUID REFERENCES partners(id) ON DELETE SET NULL;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS routing_accepted_at TIMESTAMPTZ;
ALTER TABLE skills ADD COLUMN IF NOT EXISTS routing_eval_id UUID REFERENCES skill_evals(id) ON DELETE SET NULL;

ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS routed_skill_id UUID REFERENCES skills(id) ON DELETE SET NULL;
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS routing_eval_id UUID REFERENCES skill_evals(id) ON DELETE SET NULL;
ALTER TABLE llm_usage ADD COLUMN IF NOT EXISTS routing_dial TEXT;

-- Reverse lookup for the derivation query (skill_evals rows a skill has that
-- could authorize routing) and for a later "which dials are actually live"
-- surface (R2/R4).
CREATE INDEX IF NOT EXISTS idx_skills_routing_fidelity ON skills (routing_fidelity) WHERE routing_fidelity != 'static';
CREATE INDEX IF NOT EXISTS idx_llm_usage_routed_skill ON llm_usage (routed_skill_id) WHERE routed_skill_id IS NOT NULL;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP INDEX IF EXISTS idx_llm_usage_routed_skill;
DROP INDEX IF EXISTS idx_skills_routing_fidelity;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS routing_dial;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS routing_eval_id;
ALTER TABLE llm_usage DROP COLUMN IF EXISTS routed_skill_id;
ALTER TABLE skills DROP COLUMN IF EXISTS routing_eval_id;
ALTER TABLE skills DROP COLUMN IF EXISTS routing_accepted_at;
ALTER TABLE skills DROP COLUMN IF EXISTS routing_accepted_by;
ALTER TABLE skills DROP COLUMN IF EXISTS routing_fidelity;
-- +goose StatementEnd
