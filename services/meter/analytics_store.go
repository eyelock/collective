// queryAgentAnalytics — Postgres-backed analytics query (ADR-0030).
// Pure helpers (escalationStats, buildAgentAnalyticsQuery) live in analytics.go.
package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// queryAgentAnalytics runs the per-agent rollup and assembles one
// agentAnalytics per agent, computing escalation stats in Go.
func queryAgentAnalytics(ctx context.Context, pool *pgxpool.Pool, collectiveID string, v viewer, q map[string][]string) ([]agentAnalytics, error) {
	sql, args := buildAgentAnalyticsQuery(collectiveID, v, q)
	rows, err := pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	// Preserve first-seen agent order while accumulating across status/level rows.
	order := []string{}
	byAgent := map[string]*agentAnalytics{}
	for rows.Next() {
		var agentID, agentName, engagement, status string
		var count int64
		if err := rows.Scan(&agentID, &agentName, &engagement, &status, &count); err != nil {
			return nil, err
		}
		a, ok := byAgent[agentID]
		if !ok {
			a = &agentAnalytics{
				AgentID:      agentID,
				AgentName:    agentName,
				ByStatus:     map[string]int64{},
				ByEngagement: map[string]int64{},
			}
			byAgent[agentID] = a
			order = append(order, agentID)
		}
		a.ByStatus[status] += count
		a.ByEngagement[engagement] += count
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	out := make([]agentAnalytics, 0, len(order))
	for _, id := range order {
		a := byAgent[id]
		a.Escalations, a.Total, a.EscalationRate = escalationStats(a.ByEngagement)
		out = append(out, *a)
	}
	return out, nil
}
