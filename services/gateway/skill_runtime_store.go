package main

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// pgxSkillRuntimeStore is the Postgres-backed skillRuntimeStore (ADR-0036 seam:
// SQL moved verbatim, covered by E2E chapter 60, not unit tests).
type pgxSkillRuntimeStore struct{ pool rowQuerier }

// rowQuerier is what the store needs of a pool.
type rowQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

func (s pgxSkillRuntimeStore) EnabledSkillsForAgent(ctx context.Context, agentID string) ([]skillRuntimeRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, sk.body_encrypted, sk.body_iv,
		       sk.workspace_id::text, sk.runtime_mode
		FROM skills sk
		JOIN agent_skills ags ON ags.skill_id = sk.id
		JOIN agents a ON a.id = ags.agent_id
		  AND a.collective_id = sk.collective_id AND a.workspace_id = sk.workspace_id
		WHERE ags.agent_id = $1 AND ags.enabled = true
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name`,
		agentID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillRuntimeRow
	for rows.Next() {
		var r skillRuntimeRow
		if err := rows.Scan(&r.ID, &r.Name, &r.BodyEncrypted, &r.BodyIV, &r.WorkspaceID, &r.RuntimeMode); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxSkillRuntimeStore) EnabledSkillSummariesForAgent(ctx context.Context, agentID string) ([]skillSummaryRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT sk.id::text, sk.name, COALESCE(sk.frontmatter->>'description', '')
		FROM skills sk
		JOIN agent_skills ags ON ags.skill_id = sk.id
		JOIN agents a ON a.id = ags.agent_id
		  AND a.collective_id = sk.collective_id AND a.workspace_id = sk.workspace_id
		WHERE ags.agent_id = $1 AND ags.enabled = true
		  AND sk.import_status IN ('native', 'active')
		ORDER BY sk.name`,
		agentID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []skillSummaryRow
	for rows.Next() {
		var r skillSummaryRow
		if err := rows.Scan(&r.ID, &r.Name, &r.Description); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
