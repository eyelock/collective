// Postgres-backed implementations for shadow re-scan dispatch (ADR-0181
// §Slice 3). Pure SQL/decrypt seams — E2E-covered, not unit tests (ADR-0036),
// hence the separate _store.go file (matches skill_security_store.go,
// skill_eval_store.go, and every other pgx-backed seam in this package).
package main

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/skills"
)

// pgxShadowCandidateLoader is the Postgres-backed shadowCandidateLoader.
type pgxShadowCandidateLoader struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
	logger   *slog.Logger
}

func (l pgxShadowCandidateLoader) loadStagedCandidate(ctx context.Context, skillID string) (evalSkillData, bool) {
	var d evalSkillData
	var ct, iv []byte
	err := l.pool.QueryRow(ctx, `
		SELECT sk.id::text, sk.name, i.candidate_body_encrypted, i.candidate_body_iv,
		       sk.workspace_id::text, sk.runtime_mode, coalesce(i.candidate_frontmatter, '{}')
		FROM skill_external_imports i
		JOIN skills sk ON sk.id = i.skill_id
		WHERE i.skill_id = $1 AND i.candidate_state IN ('staged', 'scanning')`,
		skillID,
	).Scan(&d.ID, &d.Name, &ct, &iv, &d.WorkspaceID, &d.RuntimeMode, &d.Frontmatter)
	if err != nil {
		return evalSkillData{}, false
	}
	wsUUID, err := uuid.Parse(d.WorkspaceID)
	if err != nil {
		return evalSkillData{}, false
	}
	body, err := skills.Decrypt(ctx, wsUUID, ct, iv, l.keyStore)
	if err != nil {
		l.logger.Warn("shadow scan: candidate decrypt failed", "skill", skillID, "err", err)
		return evalSkillData{}, false
	}
	d.Body = string(body)
	return d, true
}

// pgxShadowDispatchStore is the Postgres-backed shadowDispatchStore. The key
// store lets it hash each candidate's plaintext (ADR-0186 §3).
type pgxShadowDispatchStore struct {
	pool     *pgxpool.Pool
	keyStore skills.KeyStore
}

func (s pgxShadowDispatchStore) ListStagedCandidates(ctx context.Context, limit int) ([]stagedCandidateRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT i.skill_id::text, sk.collective_id::text, i.drift_commit, sk.workspace_id::text,
		       i.candidate_body_encrypted, i.candidate_body_iv,
		       coalesce(i.candidate_frontmatter, '{}'), i.candidate_evals_json
		FROM skill_external_imports i
		JOIN skills sk ON sk.id = i.skill_id
		WHERE i.candidate_state = 'staged'
		LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []stagedCandidateRow
	for rows.Next() {
		var r stagedCandidateRow
		var workspaceID string
		var ct, iv, frontmatter, evals []byte
		if err := rows.Scan(&r.SkillID, &r.CollectiveID, &r.DriftCommit, &workspaceID, &ct, &iv, &frontmatter, &evals); err != nil {
			return nil, err
		}
		wsUUID, err := uuid.Parse(workspaceID)
		if err != nil {
			return nil, err
		}
		body, err := skills.Decrypt(ctx, wsUUID, ct, iv, s.keyStore)
		if err != nil {
			return nil, fmt.Errorf("shadow dispatch: decrypt candidate %s: %w", r.SkillID, err)
		}
		if r.ContentHash, err = skills.ContentHash(body, frontmatter, evals); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxShadowDispatchStore) MarkCandidateScanning(ctx context.Context, skillID, scanID string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE skill_external_imports
		SET candidate_state = 'scanning', shadow_scan_id = $2
		WHERE skill_id = $1 AND candidate_state = 'staged'`,
		skillID, scanID,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

func (s pgxShadowDispatchStore) PruneSuperseded(ctx context.Context, olderThan time.Duration) (int, error) {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM skill_security_scans sc
		WHERE sc.is_shadow
		  AND sc.created_at < now() - $1::interval
		  AND NOT EXISTS (
		    SELECT 1 FROM skill_external_imports i WHERE i.shadow_scan_id = sc.id
		  )`,
		olderThan.String(),
	)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}
