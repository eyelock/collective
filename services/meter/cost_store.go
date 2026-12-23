// pgxCostStore — Postgres-backed costStore (ADR-0030). The handler + interfaces
// live in cost.go; only the SQL here.
package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxCostStore is the Postgres-backed costStore over the llm_usage ledger.
type pgxCostStore struct {
	pool *pgxpool.Pool
}

// costByVendorModelSQL rolls the ledger up per (vendor, model) for one
// collective, with an optional occurred_at lower bound ($2 NULL = no bound).
// computed_cost is cast to float8 for the JSON figure (the stored NUMERIC is the
// source of truth); unpriced rows (priced_at IS NULL) are counted, not hidden.
const costByVendorModelSQL = `
		SELECT vendor, model,
		       COUNT(*)::bigint,
		       COALESCE(SUM(input_tokens), 0)::bigint,
		       COALESCE(SUM(cache_write_tokens), 0)::bigint,
		       COALESCE(SUM(cache_read_tokens), 0)::bigint,
		       COALESCE(SUM(output_tokens), 0)::bigint,
		       COALESCE(SUM(computed_cost), 0)::float8,
		       COALESCE(MAX(currency), 'USD'),
		       COALESCE(SUM(CASE WHEN priced_at IS NULL THEN 1 ELSE 0 END), 0)::bigint
		FROM llm_usage
		WHERE collective_id = $1::uuid
		  AND ($2::timestamptz IS NULL OR occurred_at >= $2)
		GROUP BY vendor, model
		ORDER BY SUM(computed_cost) DESC
	`

func (s pgxCostStore) CostByVendorModel(ctx context.Context, collectiveID string, since time.Time) ([]vendorModelCost, error) {
	var sinceArg any
	if !since.IsZero() {
		sinceArg = since
	}
	rows, err := s.pool.Query(ctx, costByVendorModelSQL, collectiveID, sinceArg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []vendorModelCost{}
	for rows.Next() {
		var c vendorModelCost
		if err := rows.Scan(
			&c.Vendor, &c.Model, &c.Calls,
			&c.InputTokens, &c.CacheWriteTokens, &c.CacheReadTokens, &c.OutputTokens,
			&c.Cost, &c.Currency, &c.UnpricedCalls,
		); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}
