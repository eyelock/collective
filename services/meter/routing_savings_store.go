// pgxRoutingSavingsStore — Postgres-backed routingSavingsStore (ADR-0030). The
// handler + interfaces live in routing_savings.go; only the SQL here.
package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// routingSavingsBySkillSQL computes, per routed row, what the counterfactual
// model would have cost (real input tokens + the recorded ESTIMATED
// counterfactual output tokens, priced at the price book row effective as of
// occurred_at — same LATERAL / dated-model-alias pattern insertLLMUsageSQL
// uses) minus the served cost (a fact, already computed at write time), then
// aggregates per skill. A counterfactual model with no matching price-book
// row is excluded from the saving sum (counted in unpriced_rows) rather than
// treated as free. The "latest row wins" descriptive fields (served/
// counterfactual vendor+model, estimator, routing_eval_id) use DISTINCT ON
// ordered by occurred_at DESC — a skill's dial doesn't change mid-window, but
// this stays correct if it ever does.
const routingSavingsBySkillSQL = `
	WITH priced AS (
		SELECT
			u.routed_skill_id,
			u.model AS served_model,
			u.vendor AS served_vendor,
			u.computed_cost::float8 AS served_cost,
			COALESCE(u.routing_eval_id::text, '') AS routing_eval_id,
			u.counterfactual_vendor,
			u.counterfactual_model,
			COALESCE(u.counterfactual_output_estimator, '') AS counterfactual_output_estimator,
			COALESCE(u.currency, 'USD') AS currency,
			u.occurred_at,
			(cp.input_per_mtok IS NOT NULL) AS counterfactual_priced,
			COALESCE((cp.input_per_mtok * u.input_tokens + cp.output_per_mtok * u.counterfactual_output_tokens_est) / 1000000.0, 0)::float8 AS counterfactual_cost_est
		FROM llm_usage u
		LEFT JOIN LATERAL (
			SELECT input_per_mtok, output_per_mtok
			FROM llm_price_book
			WHERE vendor = u.counterfactual_vendor
			  AND (u.counterfactual_model = model OR u.counterfactual_model LIKE model || '-%')
			  AND effective_from <= u.occurred_at
			ORDER BY (u.counterfactual_model = model) DESC, length(model) DESC, effective_from DESC
			LIMIT 1
		) cp ON true
		WHERE u.collective_id = $1
		  AND u.routed_skill_id IS NOT NULL
		  AND u.counterfactual_vendor IS NOT NULL
		  AND ($2::timestamptz IS NULL OR u.occurred_at >= $2)
	),
	latest AS (
		SELECT DISTINCT ON (routed_skill_id)
			routed_skill_id, served_vendor, served_model,
			counterfactual_vendor, counterfactual_model,
			counterfactual_output_estimator, routing_eval_id, currency
		FROM priced
		ORDER BY routed_skill_id, occurred_at DESC
	)
	SELECT
		p.routed_skill_id::text,
		COALESCE(sk.name, ''),
		COALESCE(ws.slug, ''),
		COUNT(*)::bigint,
		l.served_vendor, l.served_model,
		COALESCE(SUM(p.served_cost), 0),
		l.counterfactual_vendor, l.counterfactual_model,
		l.counterfactual_output_estimator,
		COALESCE(SUM(p.counterfactual_cost_est - p.served_cost) FILTER (WHERE p.counterfactual_priced), 0),
		l.currency,
		l.routing_eval_id,
		COUNT(*) FILTER (WHERE NOT p.counterfactual_priced)::bigint
	FROM priced p
	JOIN latest l ON l.routed_skill_id = p.routed_skill_id
	LEFT JOIN skills sk ON sk.id = p.routed_skill_id
	LEFT JOIN workspaces ws ON ws.id = sk.workspace_id
	GROUP BY p.routed_skill_id, sk.name, ws.slug, l.served_vendor, l.served_model,
	         l.counterfactual_vendor, l.counterfactual_model, l.counterfactual_output_estimator,
	         l.currency, l.routing_eval_id
	ORDER BY SUM(p.counterfactual_cost_est - p.served_cost) DESC
`

// pgxRoutingSavingsStore is the Postgres-backed routingSavingsStore over the
// llm_usage ledger + skills (for the display name — never a bare UUID).
type pgxRoutingSavingsStore struct {
	pool *pgxpool.Pool
}

func (s pgxRoutingSavingsStore) RoutingSavingsBySkill(ctx context.Context, collectiveID string, since time.Time) ([]routingSavingRow, error) {
	var sinceArg any
	if !since.IsZero() {
		sinceArg = since
	}
	rows, err := s.pool.Query(ctx, routingSavingsBySkillSQL, collectiveID, sinceArg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []routingSavingRow{}
	for rows.Next() {
		var r routingSavingRow
		if err := rows.Scan(
			&r.SkillID, &r.SkillName, &r.WorkspaceSlug, &r.Calls,
			&r.ServedVendor, &r.ServedModel, &r.ServedCost,
			&r.CounterfactualVendor, &r.CounterfactualModel, &r.Estimator,
			&r.ProjectedSaving, &r.Currency, &r.RoutingEvalID, &r.UnpricedRows,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
