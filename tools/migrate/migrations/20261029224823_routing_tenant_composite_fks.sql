-- ADR-0067 tenant integrity for the ADR-0159 skill-routing columns.
--
-- The routing migrations (20260706111114_skill_routing_tier,
-- 20260707171500_routing_candidates) added single-column FKs between
-- tenant-scoped tables, so a row in one collective could reference a skill,
-- eval or partner in another. ADR-0067 requires the composite shape
--   FOREIGN KEY (collective_id, col) REFERENCES parent (collective_id, id)
-- so the database itself refuses a cross-tenant reference.
--
-- Every child collective_id here is NOT NULL, so each SET NULL action names
-- its column (Postgres 15+): a bare SET NULL on a composite FK would null
-- collective_id too and make the parent delete fail (#528,
-- 20260717110150_fix_composite_fk_set_null_collective_id).
--
-- skill_evals gains the UNIQUE (collective_id, id) target the composite FKs
-- need; both columns are already NOT NULL and id is the primary key, so it
-- cannot fail on existing data. The routing columns have never shipped, so
-- no cross-tenant rows can exist to block the composite ADD.

-- +goose Up
-- +goose StatementBegin
ALTER TABLE skill_evals ADD CONSTRAINT skill_evals_cid_id_key UNIQUE (collective_id, id);

ALTER TABLE skills DROP CONSTRAINT skills_routing_accepted_by_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_routing_accepted_by_fkey
  FOREIGN KEY (collective_id, routing_accepted_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (routing_accepted_by);

ALTER TABLE skills DROP CONSTRAINT skills_routing_eval_id_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_routing_eval_id_fkey
  FOREIGN KEY (collective_id, routing_eval_id) REFERENCES skill_evals (collective_id, id)
  ON DELETE SET NULL (routing_eval_id);

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_routed_skill_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_routed_skill_id_fkey
  FOREIGN KEY (collective_id, routed_skill_id) REFERENCES skills (collective_id, id)
  ON DELETE SET NULL (routed_skill_id);

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_routing_eval_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_routing_eval_id_fkey
  FOREIGN KEY (collective_id, routing_eval_id) REFERENCES skill_evals (collective_id, id)
  ON DELETE SET NULL (routing_eval_id);

ALTER TABLE skill_routing_candidates DROP CONSTRAINT skill_routing_candidates_skill_id_fkey;
ALTER TABLE skill_routing_candidates ADD CONSTRAINT skill_routing_candidates_skill_id_fkey
  FOREIGN KEY (collective_id, skill_id) REFERENCES skills (collective_id, id)
  ON DELETE CASCADE;

ALTER TABLE skill_routing_candidates DROP CONSTRAINT skill_routing_candidates_proven_eval_id_fkey;
ALTER TABLE skill_routing_candidates ADD CONSTRAINT skill_routing_candidates_proven_eval_id_fkey
  FOREIGN KEY (collective_id, proven_eval_id) REFERENCES skill_evals (collective_id, id)
  ON DELETE SET NULL (proven_eval_id);

ALTER TABLE skill_routing_candidates DROP CONSTRAINT skill_routing_candidates_accepted_by_fkey;
ALTER TABLE skill_routing_candidates ADD CONSTRAINT skill_routing_candidates_accepted_by_fkey
  FOREIGN KEY (collective_id, accepted_by) REFERENCES partners (collective_id, id)
  ON DELETE SET NULL (accepted_by);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE skill_routing_candidates DROP CONSTRAINT skill_routing_candidates_accepted_by_fkey;
ALTER TABLE skill_routing_candidates ADD CONSTRAINT skill_routing_candidates_accepted_by_fkey
  FOREIGN KEY (accepted_by) REFERENCES partners (id) ON DELETE SET NULL;

ALTER TABLE skill_routing_candidates DROP CONSTRAINT skill_routing_candidates_proven_eval_id_fkey;
ALTER TABLE skill_routing_candidates ADD CONSTRAINT skill_routing_candidates_proven_eval_id_fkey
  FOREIGN KEY (proven_eval_id) REFERENCES skill_evals (id) ON DELETE SET NULL;

ALTER TABLE skill_routing_candidates DROP CONSTRAINT skill_routing_candidates_skill_id_fkey;
ALTER TABLE skill_routing_candidates ADD CONSTRAINT skill_routing_candidates_skill_id_fkey
  FOREIGN KEY (skill_id) REFERENCES skills (id) ON DELETE CASCADE;

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_routing_eval_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_routing_eval_id_fkey
  FOREIGN KEY (routing_eval_id) REFERENCES skill_evals (id) ON DELETE SET NULL;

ALTER TABLE llm_usage DROP CONSTRAINT llm_usage_routed_skill_id_fkey;
ALTER TABLE llm_usage ADD CONSTRAINT llm_usage_routed_skill_id_fkey
  FOREIGN KEY (routed_skill_id) REFERENCES skills (id) ON DELETE SET NULL;

ALTER TABLE skills DROP CONSTRAINT skills_routing_eval_id_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_routing_eval_id_fkey
  FOREIGN KEY (routing_eval_id) REFERENCES skill_evals (id) ON DELETE SET NULL;

ALTER TABLE skills DROP CONSTRAINT skills_routing_accepted_by_fkey;
ALTER TABLE skills ADD CONSTRAINT skills_routing_accepted_by_fkey
  FOREIGN KEY (routing_accepted_by) REFERENCES partners (id) ON DELETE SET NULL;

ALTER TABLE skill_evals DROP CONSTRAINT skill_evals_cid_id_key;
-- +goose StatementEnd
