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
	"github.com/eyelock/collective/libs/skillversions"
)

// pgxSkillEvalStore is the Postgres-backed skillEvalStore (ADR-0036 seam:
// SQL covered by E2E chapter 61, not unit tests).
type pgxSkillEvalStore struct{ pool *pgxpool.Pool }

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
		  (skill_id, collective_id, kind, status, skill_loaded, prompt, output, detail, total_tokens, key_source, run_by, vendor, model, content_hash, skill_version_id, payer, id, token_id, token_name)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,
		        (SELECT v.id FROM skill_versions v WHERE v.skill_id = $1 AND v.content_hash = $14 ORDER BY v.seq DESC LIMIT 1),
		        NULLIF($15, ''), COALESCE(NULLIF($16, '')::uuid, gen_random_uuid()),
		        NULLIF($17, '')::uuid, NULLIF($18, ''))
		RETURNING id::text`,
		row.SkillID, row.CollectiveID, kind, row.Status, row.SkillLoaded,
		row.Prompt, row.Output, row.Detail, row.TotalTokens, row.KeySource, runBy,
		row.Vendor, row.Model, row.ContentHash, row.Payer, row.ID, row.Token.TokenID, row.Token.TokenName,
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

func (s pgxEvalSkillLoader) freezeSkillForEval(ctx context.Context, skillID, collectiveID, actorID string) (evalSkillData, bool) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		s.logger.Warn("eval: freeze begin failed", "skill", skillID, "err", err)
		return evalSkillData{}, false
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var inCollective bool
	if err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM skills WHERE id = $1 AND collective_id = $2)`,
		skillID, collectiveID,
	).Scan(&inCollective); err != nil || !inCollective {
		return evalSkillData{}, false
	}
	versionID, err := skillversions.Freeze(ctx, tx, s.keyStore, skillID, actorID)
	if err != nil {
		s.logger.Warn("eval: freeze failed", "skill", skillID, "err", err)
		return evalSkillData{}, false
	}
	if err := tx.Commit(ctx); err != nil {
		s.logger.Warn("eval: freeze commit failed", "skill", skillID, "err", err)
		return evalSkillData{}, false
	}
	return s.loadSkillVersion(ctx, skillID, collectiveID, versionID)
}

func (s pgxEvalSkillLoader) loadSkillVersion(ctx context.Context, skillID, collectiveID, versionID string) (evalSkillData, bool) {
	var d evalSkillData
	var ct, iv, evalsRaw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT s.id::text, v.name, v.body_encrypted, v.body_iv, s.workspace_id::text, s.runtime_mode,
		       coalesce(v.frontmatter, '{}'), v.id::text, v.content_hash, v.evals_json
		FROM skills s
		JOIN skill_versions v ON v.skill_id = s.id
		 AND v.id = COALESCE(NULLIF($3, '')::uuid, s.live_version_id)
		WHERE s.id = $1 AND s.collective_id = $2`,
		skillID, collectiveID, versionID,
	).Scan(&d.ID, &d.Name, &ct, &iv, &d.WorkspaceID, &d.RuntimeMode, &d.Frontmatter,
		&d.VersionID, &d.ContentHash, &evalsRaw)
	if err != nil {
		return evalSkillData{}, false
	}
	wsUUID, err := uuid.Parse(d.WorkspaceID)
	if err != nil {
		return evalSkillData{}, false
	}
	body, err := skills.Decrypt(ctx, wsUUID, ct, iv, s.keyStore)
	if err != nil {
		s.logger.Warn("eval: version decrypt failed", "skill", d.Name, "err", err)
		return evalSkillData{}, false
	}
	d.Body = string(body)
	if len(evalsRaw) > 0 {
		d.Evals = json.RawMessage(evalsRaw)
	}
	return d, true
}

// pgxSilverStore is the Postgres-backed silverStore (ADR-0140). SQL + JSONB
// marshalling covered by E2E chapter 62, excluded from unit diff-coverage (ADR-0036).
type pgxSilverStore struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
}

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

// SaveEvalsJSON writes the working copy's evals. Like any edit it does not
// reach live until the owner makes it live (ADR-0186 §2).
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
		INSERT INTO skill_evals (skill_id, collective_id, kind, status, applied_threshold, run_by, payer, token_id, token_name)
		VALUES ($1, $2, $3, 'queued', $4, $5, NULLIF($6, ''), NULLIF($7, '')::uuid, NULLIF($8, ''))
		RETURNING id::text`,
		row.SkillID, row.CollectiveID, kind, row.AppliedThreshold, runBy, row.Payer, row.Token.TokenID, row.Token.TokenName,
	).Scan(&id)
	return id, err
}

func (s pgxSilverStore) UpdateRunStatus(ctx context.Context, runID, status string) error {
	_, err := s.pool.Exec(ctx, `UPDATE skill_evals SET status = $2 WHERE id = $1`, runID, status)
	return err
}

func (s pgxSilverStore) CompleteRun(ctx context.Context, runID, status, vendor, model, contentHash string, modelPinned bool, bench json.RawMessage) error {
	_, err := s.pool.Exec(ctx,
		`UPDATE skill_evals SET status = $2, vendor = $3, model = $4, content_hash = $5, model_pinned = $6, benchmark = $7,
		        skill_version_id = (SELECT v.id FROM skill_versions v WHERE v.skill_id = skill_evals.skill_id AND v.content_hash = $5 ORDER BY v.seq DESC LIMIT 1)
		 WHERE id = $1`,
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
		SELECT id::text, kind, status, created_at, applied_threshold, benchmark, vendor, model, COALESCE(payer, ''),
		       COALESCE(token_id::text, ''), COALESCE(token_name, '')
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
		if err := rows.Scan(&it.RunID, &it.Kind, &it.Status, &created, &it.AppliedThreshold, &bench, &it.Vendor, &it.Model, &it.Payer, &it.TokenID, &it.TokenName); err != nil {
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
		SELECT id::text, kind, status, created_at, applied_threshold, benchmark, vendor, model, COALESCE(payer, ''),
		       CASE WHEN kind = 'bronze' AND status <> 'passed' THEN COALESCE(detail, '') ELSE '' END,
		       COALESCE(token_id::text, ''), COALESCE(token_name, '')
		FROM skill_evals
		WHERE id = $1 AND collective_id = $2 AND skill_id = $3`,
		runID, collectiveID, skillID,
	).Scan(&d.RunID, &d.Kind, &d.Status, &created, &d.AppliedThreshold, &bench, &d.Vendor, &d.Model, &d.Payer, &d.Reason, &d.TokenID, &d.TokenName)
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

func (s pgxSilverStore) EvalPayer(ctx context.Context, collectiveID string) (string, error) {
	var payer string
	err := s.pool.QueryRow(ctx,
		`SELECT eval_payer FROM collective_eval_settings WHERE collective_id = $1`,
		collectiveID,
	).Scan(&payer)
	if errors.Is(err, pgx.ErrNoRows) {
		return payerMember, nil
	}
	return payer, err
}

// SetEvalPayer writes only the payer: a new row takes the table's defaults for
// the rubric and sweep columns, which are the platform defaults.
func (s pgxSilverStore) SetEvalPayer(ctx context.Context, collectiveID, payer, updatedBy string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO collective_eval_settings (collective_id, eval_payer, updated_by)
		VALUES ($1, $2, $3)
		ON CONFLICT (collective_id) DO UPDATE
		SET eval_payer = EXCLUDED.eval_payer, updated_by = EXCLUDED.updated_by, updated_at = now()`,
		collectiveID, payer, updatedBy,
	)
	return err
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
