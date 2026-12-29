package main

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxAgentEvalStore is the Postgres-backed agentEvalStore (ADR-0177). SQL
// covered by E2E chapter 71, excluded from unit diff-coverage (ADR-0036).
type pgxAgentEvalStore struct{ pool *pgxpool.Pool }

func (s pgxAgentEvalStore) InsertAgentEvalRun(ctx context.Context, row agentEvalRunRow) (string, error) {
	var runBy any
	if row.RunBy != "" {
		runBy = row.RunBy
	}
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO agent_evals (agent_id, collective_id, status, run_by)
		VALUES ($1, $2, 'queued', $3)
		RETURNING id::text`,
		row.AgentID, row.CollectiveID, runBy,
	).Scan(&id)
	return id, err
}

func (s pgxAgentEvalStore) UpdateAgentEvalStatus(ctx context.Context, runID, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE agent_evals SET status = $2 WHERE id = $1`, runID, status)
	return err
}

func (s pgxAgentEvalStore) CompleteAgentEvalRun(ctx context.Context, runID, status, vendor, model, contentHash string, modelPinned bool, bench json.RawMessage) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE agent_evals SET status = $2, vendor = $3, model = $4, content_hash = $5, model_pinned = $6, benchmark = $7 WHERE id = $1`,
		runID, status, vendor, model, contentHash, modelPinned, []byte(bench),
	)
	return err
}

func (s pgxAgentEvalStore) SetAgentEvalSkillVersions(ctx context.Context, runID string, versions []agentEvalSkillVersion) error {
	raw, err := json.Marshal(versions)
	if err != nil {
		return err
	}
	_, err = s.pool.Exec(ctx, `UPDATE agent_evals SET skill_versions = $2 WHERE id = $1`, runID, raw)
	return err
}

// decodeSkillVersions reads agent_evals.skill_versions; NULL stays nil.
func decodeSkillVersions(raw []byte) ([]agentEvalSkillVersion, error) {
	if raw == nil {
		return nil, nil
	}
	var out []agentEvalSkillVersion
	err := json.Unmarshal(raw, &out)
	return out, err
}

// InsertAgentEvalCase upserts one case row. A River retry after a partial
// failure re-dispatches every runnable case, including ones an earlier
// attempt already recorded — ON CONFLICT means the retry's fresh result
// always replaces the stale one instead of duplicating the row (the unique
// constraint on (eval_id, case_id) is what makes this an upsert rather than
// a plain insert).
func (s pgxAgentEvalStore) InsertAgentEvalCase(ctx context.Context, runID string, c agentEvalCaseRow) error {
	results, _ := json.Marshal(c.Results)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO agent_eval_cases
		  (eval_id, case_id, prompt, output, results, passes, total, skipped, reachability_error)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (eval_id, case_id) DO UPDATE SET
		  prompt = EXCLUDED.prompt,
		  output = EXCLUDED.output,
		  results = EXCLUDED.results,
		  passes = EXCLUDED.passes,
		  total = EXCLUDED.total,
		  skipped = EXCLUDED.skipped,
		  reachability_error = EXCLUDED.reachability_error`,
		runID, c.CaseID, c.Prompt, c.Output, results, c.Passes, c.Total, c.Skipped, c.ReachabilityError,
	)
	return err
}

func (s pgxAgentEvalStore) ListAgentEvalRuns(ctx context.Context, agentID, collectiveID string) ([]agentRunListItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, status, created_at, benchmark, vendor, model, skill_versions
		FROM agent_evals
		WHERE agent_id = $1 AND collective_id = $2
		ORDER BY created_at DESC`,
		agentID, collectiveID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentRunListItem
	for rows.Next() {
		var it agentRunListItem
		var created time.Time
		var bench, versions []byte
		if err := rows.Scan(&it.RunID, &it.Status, &created, &bench, &it.Vendor, &it.Model, &versions); err != nil {
			return nil, err
		}
		if it.SkillVersions, err = decodeSkillVersions(versions); err != nil {
			return nil, err
		}
		it.CreatedAt = created.UTC().Format(time.RFC3339)
		it.Benchmark = json.RawMessage(bench)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s pgxAgentEvalStore) GetAgentEvalRun(ctx context.Context, runID, agentID, collectiveID string) (agentRunDetail, bool, error) {
	var d agentRunDetail
	var created time.Time
	var bench, versions []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, status, created_at, benchmark, vendor, model, skill_versions
		FROM agent_evals
		WHERE id = $1 AND agent_id = $2 AND collective_id = $3`,
		runID, agentID, collectiveID,
	).Scan(&d.RunID, &d.Status, &created, &bench, &d.Vendor, &d.Model, &versions)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentRunDetail{}, false, nil
	}
	if err != nil {
		return agentRunDetail{}, false, err
	}
	if d.SkillVersions, err = decodeSkillVersions(versions); err != nil {
		return agentRunDetail{}, false, err
	}
	d.CreatedAt = created.UTC().Format(time.RFC3339)
	d.Benchmark = json.RawMessage(bench)
	return d, true, nil
}

func (s pgxAgentEvalStore) GetAgentEvalRunCases(ctx context.Context, runID string) ([]agentCaseDetail, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT case_id, prompt, output, results, passes, total, skipped, reachability_error
		FROM agent_eval_cases
		WHERE eval_id = $1
		ORDER BY case_id`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []agentCaseDetail
	for rows.Next() {
		var c agentCaseDetail
		var results []byte
		if err := rows.Scan(&c.CaseID, &c.Prompt, &c.Output, &results, &c.Passes, &c.Total, &c.Skipped, &c.ReachabilityError); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(results, &c.Results)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s pgxAgentEvalStore) EvalMemberID(ctx context.Context, collectiveID string) (string, bool, error) {
	var id string
	err := s.pool.QueryRow(ctx,
		`SELECT id::text FROM partners WHERE collective_id = $1 AND username = 'agent-eval-runner'`,
		collectiveID,
	).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return id, true, nil
}

func (s pgxAgentEvalStore) AgentSkillContentHashes(ctx context.Context, agentID, collectiveID string) ([]string, error) {
	// The agent runs its skills' live versions (ADR-0186), so its definition
	// is built from their plaintext content hashes.
	rows, err := s.pool.Query(ctx, `
		SELECT v.content_hash
		FROM agent_skills ags
		JOIN skills sk ON sk.id = ags.skill_id
		JOIN skill_versions v ON v.id = sk.live_version_id
		WHERE ags.agent_id = $1 AND ags.enabled = true AND sk.collective_id = $2`,
		agentID, collectiveID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var hash string
		if err := rows.Scan(&hash); err != nil {
			return nil, err
		}
		out = append(out, hash)
	}
	return out, rows.Err()
}

func (s pgxAgentEvalStore) GetAgentEvalSuite(ctx context.Context, agentID, collectiveID string) (agentEvalSuite, bool, error) {
	var suite agentEvalSuite
	var doc []byte
	err := s.pool.QueryRow(ctx, `
		SELECT evals_json, revision FROM agent_eval_suites
		WHERE agent_id = $1 AND collective_id = $2`,
		agentID, collectiveID,
	).Scan(&doc, &suite.Revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return agentEvalSuite{}, false, nil
	}
	if err != nil {
		return agentEvalSuite{}, false, err
	}
	suite.Evals = doc
	return suite, true, nil
}

func (s pgxAgentEvalStore) SaveAgentEvalSuite(ctx context.Context, agentID, collectiveID string, doc json.RawMessage, from int) (int, bool, error) {
	// One statement each way, so two saves from the same revision cannot both win.
	query := `UPDATE agent_eval_suites SET evals_json = $3, revision = revision + 1, updated_at = now()
		WHERE agent_id = $1 AND collective_id = $2 AND revision = $4
		RETURNING revision`
	args := []any{agentID, collectiveID, []byte(doc), from}
	if from == 0 {
		query = `INSERT INTO agent_eval_suites (agent_id, collective_id, evals_json)
			VALUES ($1, $2, $3)
			ON CONFLICT (collective_id, agent_id) DO NOTHING
			RETURNING revision`
		args = args[:3]
	}
	var revision int
	err := s.pool.QueryRow(ctx, query, args...).Scan(&revision)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return revision, true, nil
}
