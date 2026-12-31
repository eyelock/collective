// queryGroupedUsage — Postgres-backed grouped usage query (ADR-0030).
// Pure helpers (buildGroupedQuery, writeCSV) live in usage_grouped.go.
package main

import (
	"context"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
)

// queryGroupedUsage runs the aggregated query and returns one groupedRow
// per dimension value.
func queryGroupedUsage(ctx context.Context, pool *pgxpool.Pool, collectiveID string, v viewer, q map[string][]string) ([]groupedRow, string, error) {
	sql, args, groupBy := buildGroupedQuery(collectiveID, v, q)
	if sql == "" {
		return nil, "", nil
	}
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, groupBy, err
	}
	defer rows.Close()

	out := []groupedRow{}
	for rows.Next() {
		var r groupedRow
		switch groupBy {
		case "agent":
			if err := rows.Scan(&r.AgentID, &r.AgentName, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		case "caller":
			if err := rows.Scan(&r.CallerPartner, &r.CallerUsername, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		case "owner":
			if err := rows.Scan(&r.OwnerPartner, &r.OwnerUsername, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		case "day":
			if err := rows.Scan(&r.PeriodDay, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		case "week", "month":
			if err := rows.Scan(&r.Period, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		case "status":
			if err := rows.Scan(&r.Status, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		case "collective":
			if err := rows.Scan(&r.CollectiveID, &r.InteractionCount); err != nil {
				return nil, groupBy, err
			}
		}
		out = append(out, r)
	}
	if len(out) == meterListTruncationLimit {
		slog.Default().Warn("grouped usage list truncated at LIMIT cap",
			"collective_id", collectiveID, "group_by", groupBy, "limit", meterListTruncationLimit)
	}
	return out, groupBy, nil
}
