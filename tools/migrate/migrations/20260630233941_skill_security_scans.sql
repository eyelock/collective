-- +goose Up
-- +goose StatementBegin
------------------------------------------------------------------------------
-- ADR-0145 — Security shield: scanner-adapter pattern over River fan-out.
--
-- Separate tables from skill_evals on purpose: grade (Bronze/Silver/Gold) and
-- shield are explicitly orthogonal axes (ADR-0133 — "a skill can be Gold and
-- malicious"). A `kind` value here would let the two be derived from the same
-- row, which is exactly what must never happen.
--
--   * skill_security_scans         — parent: one row per "run security scan"
--                                    click, joins N adapter results.
--   * skill_security_scan_results  — child: one row per adapter per run.
------------------------------------------------------------------------------

CREATE TABLE skill_security_scans (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  skill_id      UUID        NOT NULL REFERENCES skills(id) ON DELETE CASCADE,
  collective_id UUID        NOT NULL REFERENCES collectives(id) ON DELETE CASCADE,
  -- queued/running are pre-terminal (a scan is a fan-out of background jobs,
  -- same lifecycle shape as Silver, ADR-0140). clean/flagged/inconclusive are
  -- terminal. inconclusive = at least one adapter errored — fail-closed, never
  -- treated as clean (ADR-0145 §4).
  status        TEXT        NOT NULL DEFAULT 'queued'
                CHECK (status IN ('queued', 'running', 'clean', 'flagged', 'inconclusive')),
  -- Worst-case severity across all adapter results once terminal.
  severity      TEXT        NOT NULL DEFAULT '',
  run_by        UUID        REFERENCES partners(id) ON DELETE SET NULL,
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at  TIMESTAMPTZ
);

CREATE INDEX idx_skill_security_scans_skill ON skill_security_scans (skill_id, created_at DESC);

CREATE TABLE skill_security_scan_results (
  id            UUID        PRIMARY KEY DEFAULT gen_random_uuid(),
  scan_id       UUID        NOT NULL REFERENCES skill_security_scans(id) ON DELETE CASCADE,
  -- Stable adapter id, e.g. 'skillspector'. Future adapters register more rows
  -- per scan without any schema change.
  adapter       TEXT        NOT NULL,
  status        TEXT        NOT NULL DEFAULT 'queued'
                CHECK (status IN ('queued', 'running', 'passed', 'flagged', 'error')),
  risk_score    INTEGER     NOT NULL DEFAULT 0,
  severity      TEXT        NOT NULL DEFAULT '',
  -- []skillspec.Finding-shaped: [{field, message, severity}, ...].
  findings      JSONB       NOT NULL DEFAULT '[]',
  -- The adapter's full native verdict, kept for audit/debugging.
  raw_output    JSONB       NOT NULL DEFAULT '{}',
  created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
  completed_at  TIMESTAMPTZ
);

CREATE INDEX idx_skill_security_scan_results_scan ON skill_security_scan_results (scan_id);
-- +goose StatementEnd

-- +goose Down
-- +goose StatementBegin
DROP TABLE IF EXISTS skill_security_scan_results;
DROP TABLE IF EXISTS skill_security_scans;
-- +goose StatementEnd
