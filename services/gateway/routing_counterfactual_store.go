package main

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxRoutingEstimatorStore is the Postgres-backed routingEstimatorStore
// (ADR-0036 seam: SQL here, selection logic in routing_counterfactual.go).
type pgxRoutingEstimatorStore struct{ pool *pgxpool.Pool }

// historicalMeanOutputTokensSQL averages output_tokens across every llm_usage
// row this skill has on the given model, from BOTH sources ADR-0159 §6 names:
// eval rows (Bronze/Silver/Gold runs stamp skill_id, source='eval') and any
// prior real serves on this model (a routed dispatch stamps routed_skill_id,
// never skill_id — see emitLLMUsage vs emitEvalLLMUsage). ROUND to the
// nearest token; a skill with no rows on this model yet returns no row at
// all (found=false), not zero.
const historicalMeanOutputTokensSQL = `
	SELECT ROUND(AVG(output_tokens))::bigint
	FROM llm_usage
	WHERE (skill_id = $1::uuid OR routed_skill_id = $1::uuid) AND model = $2
`

func (s pgxRoutingEstimatorStore) HistoricalMeanOutputTokens(ctx context.Context, skillID, model string) (int64, bool, error) {
	var mean *int64
	err := s.pool.QueryRow(ctx, historicalMeanOutputTokensSQL, skillID, model).Scan(&mean)
	if err != nil {
		if err == pgx.ErrNoRows {
			return 0, false, nil
		}
		return 0, false, err
	}
	if mean == nil {
		// AVG() over zero matching rows is SQL NULL, not an error — no history yet.
		return 0, false, nil
	}
	return *mean, true, nil
}
