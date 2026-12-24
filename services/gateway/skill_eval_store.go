package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// pgxSkillEvalStore is the Postgres-backed skillEvalStore (ADR-0036 seam:
// SQL covered by E2E chapter 61, not unit tests).
type pgxSkillEvalStore struct{ pool *pgxpool.Pool }

func (s pgxSkillEvalStore) CurrentContentHash(ctx context.Context, skillID, collectiveID string) (string, bool, error) {
	return fetchSkillContentHash(ctx, s.pool, skillID, collectiveID)
}

func (s pgxSkillEvalStore) InsertSkillEval(ctx context.Context, row skillEvalRow) (string, error) {
	var runBy any
	if row.RunBy != "" {
		runBy = row.RunBy
	}
	kind := row.Kind
	if kind == "" {
		kind = "bronze"
	}
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO skill_evals
		  (skill_id, collective_id, kind, status, skill_loaded, prompt, output, detail, total_tokens, key_source, run_by, vendor, model, content_hash)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14)
		RETURNING id::text`,
		row.SkillID, row.CollectiveID, kind, row.Status, row.SkillLoaded,
		row.Prompt, row.Output, row.Detail, row.TotalTokens, row.KeySource, runBy,
		row.Vendor, row.Model, row.ContentHash,
	).Scan(&id)
	return id, err
}

// pgxEvalSkillLoader is the Postgres-backed evalSkillLoader (ADR-0036 seam:
// SQL + decrypt covered by E2E chapter 61, not unit tests).
type pgxEvalSkillLoader struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
	logger   *slog.Logger
}

func (s pgxEvalSkillLoader) loadSkillForEval(ctx context.Context, skillID, collectiveID string) (evalSkillData, bool) {
	var d evalSkillData
	var ct, iv []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, name, body_encrypted, body_iv, workspace_id::text, runtime_mode,
		       coalesce(frontmatter, '{}')
		FROM skills WHERE id = $1 AND collective_id = $2`,
		skillID, collectiveID,
	).Scan(&d.ID, &d.Name, &ct, &iv, &d.WorkspaceID, &d.RuntimeMode, &d.Frontmatter)
	if err != nil {
		return evalSkillData{}, false
	}
	wsUUID, err := uuid.Parse(d.WorkspaceID)
	if err != nil {
		return evalSkillData{}, false
	}
	body, err := skills.Decrypt(ctx, wsUUID, ct, iv, s.keyStore)
	if err != nil {
		s.logger.Warn("eval: skill decrypt failed", "skill", d.Name, "err", err)
		return evalSkillData{}, false
	}
	d.Body = string(body)
	return d, true
}

// pgxSilverStore is the Postgres-backed silverStore (ADR-0140). SQL + JSONB
// marshalling covered by E2E chapter 62, excluded from unit diff-coverage (ADR-0036).
type pgxSilverStore struct{ pool *pgxpool.Pool }

func (s pgxSilverStore) GetEvalsJSON(ctx context.Context, skillID, collectiveID string) (json.RawMessage, bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT evals_json FROM skills WHERE id = $1 AND collective_id = $2`,
		skillID, collectiveID,
	).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return json.RawMessage(raw), true, nil
}

func (s pgxSilverStore) SaveEvalsJSON(ctx context.Context, skillID, collectiveID string, raw json.RawMessage) (bool, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE skills SET evals_json = $3 WHERE id = $1 AND collective_id = $2`,
		skillID, collectiveID, []byte(raw),
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s pgxSilverStore) InsertSilverRun(ctx context.Context, row silverRunRow) (string, error) {
	var runBy any
	if row.RunBy != "" {
		runBy = row.RunBy
	}
	kind := row.Kind
	if kind == "" {
		kind = "silver"
	}
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO skill_evals (skill_id, collective_id, kind, status, applied_threshold, run_by)
		VALUES ($1, $2, $3, 'queued', $4, $5)
		RETURNING id::text`,
		row.SkillID, row.CollectiveID, kind, row.AppliedThreshold, runBy,
	).Scan(&id)
	return id, err
}

func (s pgxSilverStore) UpdateRunStatus(ctx context.Context, runID, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE skill_evals SET status = $2 WHERE id = $1`, runID, status)
	return err
}

func (s pgxSilverStore) CurrentContentHash(ctx context.Context, skillID, collectiveID string) (string, bool, error) {
	return fetchSkillContentHash(ctx, s.pool, skillID, collectiveID)
}

func (s pgxSilverStore) CompleteRun(ctx context.Context, runID, status, vendor, model, contentHash string, modelPinned bool, bench json.RawMessage) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE skill_evals SET status = $2, vendor = $3, model = $4, content_hash = $5, model_pinned = $6, benchmark = $7 WHERE id = $1`,
		runID, status, vendor, model, contentHash, modelPinned, []byte(bench),
	)
	return err
}

func (s pgxSilverStore) InsertEvalCase(ctx context.Context, runID string, c evalCaseRow) error {
	results, _ := json.Marshal(c.Results)
	_, err := s.pool.Exec(ctx, `
		INSERT INTO skill_eval_cases
		  (eval_id, case_id, prompt, with_output, without_output, results, with_passes, without_passes, total, skipped)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)`,
		runID, c.CaseID, c.Prompt, c.WithOutput, c.WithoutOutput, results,
		c.WithPasses, c.WithoutPasses, c.Total, c.Skipped,
	)
	return err
}

func (s pgxSilverStore) ListRuns(ctx context.Context, skillID, collectiveID string) ([]runListItem, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, kind, status, created_at, applied_threshold, benchmark, vendor, model
		FROM skill_evals
		WHERE skill_id = $1 AND collective_id = $2
		ORDER BY created_at DESC`,
		skillID, collectiveID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []runListItem
	for rows.Next() {
		var it runListItem
		var created time.Time
		var bench []byte
		if err := rows.Scan(&it.RunID, &it.Kind, &it.Status, &created, &it.AppliedThreshold, &bench, &it.Vendor, &it.Model); err != nil {
			return nil, err
		}
		it.CreatedAt = created.UTC().Format(time.RFC3339)
		it.Benchmark = json.RawMessage(bench)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s pgxSilverStore) GetRun(ctx context.Context, skillID, runID, collectiveID string) (runDetail, bool, error) {
	var d runDetail
	var created time.Time
	var bench []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, kind, status, created_at, applied_threshold, benchmark, vendor, model
		FROM skill_evals
		WHERE id = $1 AND collective_id = $2 AND skill_id = $3`,
		runID, collectiveID, skillID,
	).Scan(&d.RunID, &d.Kind, &d.Status, &created, &d.AppliedThreshold, &bench, &d.Vendor, &d.Model)
	if errors.Is(err, pgx.ErrNoRows) {
		return runDetail{}, false, nil
	}
	if err != nil {
		return runDetail{}, false, err
	}
	d.CreatedAt = created.UTC().Format(time.RFC3339)
	d.Benchmark = json.RawMessage(bench)
	return d, true, nil
}

func (s pgxSilverStore) GetRunCases(ctx context.Context, runID string) ([]caseDetail, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT case_id, prompt, with_output, without_output, results, with_passes, without_passes, total, skipped
		FROM skill_eval_cases
		WHERE eval_id = $1
		ORDER BY case_id`,
		runID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []caseDetail
	for rows.Next() {
		var c caseDetail
		var results []byte
		if err := rows.Scan(&c.CaseID, &c.Prompt, &c.WithOutput, &c.WithoutOutput, &results,
			&c.WithPasses, &c.WithoutPasses, &c.Total, &c.Skipped); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(results, &c.Results)
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s pgxSilverStore) CollectiveEvalSettings(ctx context.Context, collectiveID string) (float64, int, bool, error) {
	var threshold float64
	var minCases int
	err := s.pool.QueryRow(ctx,
		`SELECT silver_pass_threshold, min_case_count FROM collective_eval_settings WHERE collective_id = $1`,
		collectiveID,
	).Scan(&threshold, &minCases)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, false, nil
	}
	if err != nil {
		return 0, 0, false, err
	}
	return threshold, minCases, true, nil
}

func (s pgxSilverStore) PartnerEvalSettings(ctx context.Context, partnerID string) (float64, bool, error) {
	var threshold float64
	err := s.pool.QueryRow(ctx,
		`SELECT silver_pass_threshold FROM partner_eval_settings WHERE partner_id = $1`,
		partnerID,
	).Scan(&threshold)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, false, nil
	}
	if err != nil {
		return 0, false, err
	}
	return threshold, true, nil
}

func (s pgxSilverStore) LoadSiblingDescriptions(ctx context.Context, skillID, workspaceID string) ([]string, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT coalesce(frontmatter->>'description', '')
		   FROM skills
		  WHERE workspace_id = $2
		    AND id != $1
		    AND coalesce(frontmatter->>'description', '') != ''
		  LIMIT 5`,
		skillID, workspaceID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}
