package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxEvalSuiteStore is the Postgres-backed evalSuiteStore.
type pgxEvalSuiteStore struct{ pool *pgxpool.Pool }

// ListEvalSuites reads skills and agents together, in the order the page shows
// them. It decides nothing about who may see them.
func (s pgxEvalSuiteStore) ListEvalSuites(ctx context.Context, collectiveID string, after suiteKey, limit int) ([]evalSuiteRow, error) {
	rows, err := s.pool.Query(ctx, `
		WITH suites AS (
			SELECT 'skill' AS kind, s.id, s.name, lower(s.name) AS sort_name, s.workspace_id::text AS workspace_id,
			       CASE WHEN jsonb_typeof(s.evals_json->'evals') = 'array'
			            THEN jsonb_array_length(s.evals_json->'evals') ELSE 0 END AS cases
			FROM skills s
			WHERE s.collective_id = $1 AND s.evals_json IS NOT NULL
			UNION ALL
			SELECT 'agent', a.id, a.name, lower(a.name), '',
			       CASE WHEN jsonb_typeof(e.evals_json->'evals') = 'array'
			            THEN jsonb_array_length(e.evals_json->'evals') ELSE 0 END
			FROM agent_eval_suites e
			JOIN agents a ON a.collective_id = e.collective_id AND a.id = e.agent_id
			WHERE e.collective_id = $1
		), page AS (
			SELECT * FROM suites
			WHERE cases > 0 AND (sort_name, kind, id::text) > ($2, $3, $4)
			ORDER BY sort_name, kind, id::text
			LIMIT $5
		)
		SELECT p.kind, p.id::text, p.name, p.sort_name, p.workspace_id, p.cases,
		       r.id, r.tier, r.status, r.created_at
		FROM page p
		LEFT JOIN LATERAL (
			(SELECT id::text, kind AS tier, status, created_at FROM skill_evals
			 WHERE p.kind = 'skill' AND skill_id = p.id AND collective_id = $1
			   AND kind IN ('bronze', 'silver', 'gold')
			 ORDER BY created_at DESC LIMIT 1)
			UNION ALL
			(SELECT id::text, '', status, created_at FROM agent_evals
			 WHERE p.kind = 'agent' AND agent_id = p.id AND collective_id = $1
			 ORDER BY created_at DESC LIMIT 1)
		) r ON true
		ORDER BY p.sort_name, p.kind, p.id::text`,
		collectiveID, after.Name, after.Kind, after.ID, limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []evalSuiteRow
	for rows.Next() {
		var row evalSuiteRow
		var runID, tier, status *string
		var created *time.Time
		if err := rows.Scan(&row.key.Kind, &row.key.ID, &row.item.Name, &row.key.Name, &row.workspaceID, &row.item.Cases,
			&runID, &tier, &status, &created); err != nil {
			return nil, err
		}
		row.item.Kind, row.item.ID = row.key.Kind, row.key.ID
		if runID != nil {
			row.item.LastRun = &suiteLastRun{RunID: *runID, Tier: *tier, Status: *status, CreatedAt: created.UTC().Format(time.RFC3339)}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
