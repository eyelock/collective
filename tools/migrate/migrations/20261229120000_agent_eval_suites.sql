-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0177 §3 — an agent's eval suite is stored with the agent, and goes with
-- it. revision counts the saves: an editor saves from the revision they read.
--
-- Runs now follow their agent too, as its prompt does. A run whose agent was
-- already deleted is removed here, so the constraint can be added.
------------------------------------------------------------------------------
CREATE TABLE agent_eval_suites (
  collective_id UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  agent_id      UUID        NOT NULL,
  evals_json    JSONB       NOT NULL,
  revision      INTEGER     NOT NULL DEFAULT 1,
  updated_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  PRIMARY KEY (collective_id, agent_id),
  FOREIGN KEY (collective_id, agent_id) REFERENCES agents (collective_id, id) ON DELETE CASCADE
);

DELETE FROM agent_evals e
WHERE NOT EXISTS (SELECT 1 FROM agents a WHERE a.collective_id = e.collective_id AND a.id = e.agent_id);

ALTER TABLE agent_evals ADD CONSTRAINT agent_evals_agent_id_fkey
  FOREIGN KEY (collective_id, agent_id) REFERENCES agents (collective_id, id) ON DELETE CASCADE;
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
ALTER TABLE agent_evals DROP CONSTRAINT IF EXISTS agent_evals_agent_id_fkey;
DROP TABLE IF EXISTS agent_eval_suites;
-- +goose StatementEnd
