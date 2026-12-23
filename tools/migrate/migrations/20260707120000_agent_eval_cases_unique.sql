-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0170 — a River retry of a partially-failed agent-eval run re-dispatched
-- every runnable case, including ones whose row the earlier attempt had
-- already inserted, duplicating agent_eval_cases rows with no way to tell
-- which insert is authoritative. A unique constraint on (eval_id, case_id)
-- makes a case row upsertable, so the worker's insert (agent_eval_store.go)
-- can be changed to ON CONFLICT DO UPDATE and a retry's fresh result always
-- wins over the earlier attempt's stale one.
------------------------------------------------------------------------------
ALTER TABLE agent_eval_cases
  ADD CONSTRAINT agent_eval_cases_eval_case_unique UNIQUE (eval_id, case_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_eval_cases DROP CONSTRAINT IF EXISTS agent_eval_cases_eval_case_unique;
-- +goose StatementEnd
