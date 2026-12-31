// pgxDistributionStore — Postgres-backed distributionStore (ADR-0030).
// The handler + interfaces live in distribution.go; only the SQL here.
package main

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pgxDistributionStore is the Postgres-backed distributionStore.
type pgxDistributionStore struct {
	pool *pgxpool.Pool
}

func (s pgxDistributionStore) GetPolicy(ctx context.Context, collectiveID string) (distributionPolicy, error) {
	p := distributionPolicy{}
	err := s.pool.QueryRow(ctx, `
		SELECT method,
		       markup_multiplier::float8,
		       collective_key_markup::float8,
		       partner_key_markup::float8,
		       concierge_cost_allocation,
		       currency
		FROM cost_distribution_policy
		WHERE collective_id = $1::uuid
	`, collectiveID).Scan(&p.Method, &p.MarkupMultiplier, &p.CollectiveKeyMarkup,
		&p.PartnerKeyMarkup, &p.ConciergeAllocation, &p.Currency)
	if errors.Is(err, pgx.ErrNoRows) {
		// Unconfigured collective → the cost-sharing co-op defaults: pass-through
		// platform cost (markup 1.0), nothing billed for collective/partner BYOK,
		// concierge pool shared evenly.
		return distributionPolicy{
			Method:              "usage_proportional",
			MarkupMultiplier:    1.0,
			CollectiveKeyMarkup: 0.0,
			PartnerKeyMarkup:    0.0,
			ConciergeAllocation: "even",
			Currency:            "USD",
		}, nil
	}
	return p, err
}

func (s pgxDistributionStore) PartnerUsage(ctx context.Context, collectiveID, method string) ([]partnerCost, error) {
	rows, err := s.pool.Query(ctx, partnerUsageSQL(method), collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []partnerCost{}
	for rows.Next() {
		var r partnerCost
		if err := rows.Scan(&r.PartnerID, &r.Username, &r.Interactions); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s pgxDistributionStore) UnpricedCalls(ctx context.Context, collectiveID string, since time.Time) (int64, error) {
	var sinceArg any
	if !since.IsZero() {
		sinceArg = since
	}
	var n int64
	err := s.pool.QueryRow(ctx, `
		SELECT COUNT(*)::bigint
		FROM llm_usage
		WHERE collective_id = $1::uuid
		  AND priced_at IS NULL
		  AND ($2::timestamptz IS NULL OR occurred_at >= $2)
	`, collectiveID, sinceArg).Scan(&n)
	return n, err
}

func (s pgxDistributionStore) PartnerCost(ctx context.Context, collectiveID, method string, since time.Time) ([]partnerCostRow, error) {
	var sinceArg any
	if !since.IsZero() {
		sinceArg = since
	}
	rows, err := s.pool.Query(ctx, partnerCostSQL(method), collectiveID, sinceArg)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []partnerCostRow{}
	for rows.Next() {
		var r partnerCostRow
		if err := rows.Scan(&r.PartnerID, &r.Username,
			&r.AgentPlatform, &r.AgentCollective, &r.AgentPartner,
			&r.ConciergePlatform, &r.ConciergeCollective, &r.ConciergePartner,
			&r.SharedPlatform, &r.SharedCollective, &r.SharedPartner,
			&r.UnpricedCalls,
		); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}
