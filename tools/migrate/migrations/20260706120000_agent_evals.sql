-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0177 — agent behavioural evals.
--
-- Mirrors skill_evals/skill_eval_cases (ADR-0156/0140) but as its own pair of
-- tables, not a `subject_kind` column bolted onto skill_evals — skill_evals'
-- semantics are medallion-loaded and Gold/routing now READ it as a financial
-- authorization source (ADR-0177 §1). Single-leg (no with/without-skill
-- baseline: an agent eval dispatches once, through the real /v1/interact
-- path, as a real collective member — ADR-0177 §4).
--
-- agent_id is NOT a foreign key: agents live in the registry's domain, not
-- gateway-owned tables in this schema slice, mirroring how agent_acls/
-- interactions already reference agent_id by convention without a formal FK.
------------------------------------------------------------------------------

CREATE TABLE agent_evals (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  agent_id      UUID        NOT NULL,
  collective_id UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  -- kind is a future-proofing rung discriminator, mirroring skill_evals.kind;
  -- this build only ever writes 'behavioural'.
  kind          TEXT        NOT NULL DEFAULT 'behavioural',
  status        TEXT        NOT NULL DEFAULT 'queued'
                  CHECK (status IN ('queued', 'running', 'passed', 'failed', 'error')),
  -- The JUDGE's resolved model (the synthetic agent-eval-judge persona), NOT
  -- the tested agent's own model — unlike skill_evals.vendor/model, where the
  -- eval subject IS Silver's harness, so vendor/model legitimately name the
  -- thing under test. InteractResponse (types.go) has no field to surface the
  -- real /v1/interact dispatch's resolved vendor/model back to this worker
  -- (ADR-0177 §4/§8); plumbing that through would widen a response type used
  -- elsewhere, so it's left as a documented limitation, not fixed here.
  vendor        TEXT        NOT NULL DEFAULT '',
  model         TEXT        NOT NULL DEFAULT '',
  -- true only when the JUDGE call was pinned to an explicit model (ADR-0177
  -- §4 — the real-agent dispatch leg always resolves the agent's own model
  -- chain, never overridden per-run).
  model_pinned  BOOLEAN     NOT NULL DEFAULT false,
  -- sha256(system_prompt + sorted enabled-skill content hashes) as of this run
  -- (ADR-0177 §1) — a future staleness check's comparison point.
  content_hash  TEXT        NOT NULL DEFAULT '',
  -- {"cases_run","passes","total","pass_rate","reachability_failures"}.
  benchmark     JSONB       NOT NULL DEFAULT '{}',
  run_by        UUID        REFERENCES partners(id) ON DELETE SET NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_agent_evals_agent ON agent_evals (agent_id, created_at DESC);
CREATE INDEX idx_agent_evals_collective ON agent_evals (collective_id);

CREATE TABLE agent_eval_cases (
  id                 UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  eval_id            UUID        NOT NULL REFERENCES agent_evals(id) ON DELETE CASCADE,
  -- matches the integer id of the case in the fixture's evals.json.
  case_id            INTEGER     NOT NULL,
  prompt             TEXT        NOT NULL DEFAULT '',
  output             TEXT        NOT NULL DEFAULT '',
  -- {assertion_results, check_results, summary} — the same agentskills.io
  -- grading.json shape Silver already stores (ADR-0140 §1).
  results            JSONB       NOT NULL DEFAULT '{}',
  passes             INTEGER     NOT NULL DEFAULT 0,
  total              INTEGER     NOT NULL DEFAULT 0,
  skipped            BOOLEAN     NOT NULL DEFAULT false,
  -- Non-empty iff the real /v1/interact dispatch itself did not reach
  -- status="ok" (denied/error) — the gap-3 ACL-reachability guard (ADR-0177
  -- §4), kept distinguishable from an ordinary assertion/check failure.
  reachability_error TEXT        NOT NULL DEFAULT '',
  created_at         TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE INDEX idx_agent_eval_cases_eval ON agent_eval_cases (eval_id);

------------------------------------------------------------------------------
-- The designated eval-member identity (ADR-0177 §4). One fixed-username
-- Partner per collective, no Keycloak login, no workspace — it exists only to
-- be the caller a real /v1/interact dispatch authenticates as, so an agent's
-- ACL is resolved for a genuine collective member rather than bypassed. No
-- network_membership row → the registry's Standing() resolves it to 'partner'
-- (an ordinary full member), exactly the caller a 'collective'/'open' ACL
-- grant is written for.
--
-- Seeded for c0 only (today's only collective with pilot fixtures); a fresh
-- collective provisioned later needs its own row — tracked as a provisioning
-- follow-up (tools/provision-partner), not solved in this migration.
------------------------------------------------------------------------------
INSERT INTO partners (id, collective_id, username, display_name) VALUES
  ('00000000-0000-0000-0000-0000000000e1', '0c000000-0000-0000-0000-000000000000',
   'agent-eval-runner', 'Agent Eval Runner (system)')
ON CONFLICT (collective_id, username) DO NOTHING;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DELETE FROM partners WHERE id = '00000000-0000-0000-0000-0000000000e1';
DROP TABLE IF EXISTS agent_eval_cases;
DROP TABLE IF EXISTS agent_evals;
-- +goose StatementEnd
