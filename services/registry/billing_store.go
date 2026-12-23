package main

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// CostDistributionPolicy mirrors one cost_distribution_policy row (ADR-0033,
// flipped to true cost by ADR-0118). The proxy `unit_cost` is gone; distribution
// now sums real `computed_cost`, and each key_source is a billable bucket with
// its own markup (platform=markup_multiplier default 1.0, collective/partner
// default 0.0 — a tax on either is a value change here). concierge_cost_allocation
// splits the collective-borne concierge pool (even | per_caller). The NUMERIC
// markups are exposed as float64 (cast via ::float8) — display/config values, not
// a ledger.
type CostDistributionPolicy struct {
	CollectiveID        string  `json:"collective_id"`
	Method              string  `json:"method"`
	MarkupMultiplier    float64 `json:"markup_multiplier"`
	CollectiveKeyMarkup float64 `json:"collective_key_markup"`
	PartnerKeyMarkup    float64 `json:"partner_key_markup"`
	ConciergeAllocation string  `json:"concierge_cost_allocation"`
	Currency            string  `json:"currency"`
	UpdatedAt           string  `json:"updated_at,omitempty"`
	UpdatedBy           string  `json:"updated_by,omitempty"`
}

// billingStore is the data-access seam for the cost-distribution policy
// (ADR-0030 / ADR-0033). The handlers depend on this interface, not on
// *pgxpool.Pool, so their authz + validation branches can be unit-tested with
// a fake — no live Postgres. pgxBillingStore is the production implementation.
type billingStore interface {
	// GetPolicy returns the collective's policy. pgx.ErrNoRows when none has
	// been configured — callers treat that as "unset", not an error.
	GetPolicy(ctx context.Context, collectiveID string) (CostDistributionPolicy, error)

	// UpsertPolicy writes the single policy row for the collective and returns
	// the stored result. p.UpdatedBy is the configuring Partner ("" leaves it
	// NULL). Idempotent per collective via ON CONFLICT (collective_id).
	UpsertPolicy(ctx context.Context, p CostDistributionPolicy) (CostDistributionPolicy, error)
}

// pgxBillingStore is the Postgres-backed billingStore.
type pgxBillingStore struct {
	pool *pgxpool.Pool
}

const billingPolicyCols = `collective_id::text, method,
	markup_multiplier::float8, collective_key_markup::float8, partner_key_markup::float8,
	concierge_cost_allocation, currency,
	to_char(updated_at, 'YYYY-MM-DD"T"HH24:MI:SSOF'), COALESCE(updated_by::text, '')`

func scanPolicy(row interface {
	Scan(...any) error
}) (CostDistributionPolicy, error) {
	var p CostDistributionPolicy
	err := row.Scan(&p.CollectiveID, &p.Method, &p.MarkupMultiplier, &p.CollectiveKeyMarkup,
		&p.PartnerKeyMarkup, &p.ConciergeAllocation, &p.Currency, &p.UpdatedAt, &p.UpdatedBy)
	return p, err
}

func (s pgxBillingStore) GetPolicy(ctx context.Context, collectiveID string) (CostDistributionPolicy, error) {
	return scanPolicy(s.pool.QueryRow(ctx, `
		SELECT `+billingPolicyCols+`
		FROM cost_distribution_policy
		WHERE collective_id = $1
	`, collectiveID))
}

func (s pgxBillingStore) UpsertPolicy(ctx context.Context, p CostDistributionPolicy) (CostDistributionPolicy, error) {
	var ub any
	if p.UpdatedBy != "" {
		ub = p.UpdatedBy
	}
	return scanPolicy(s.pool.QueryRow(ctx, `
		INSERT INTO cost_distribution_policy
			(collective_id, method, markup_multiplier, collective_key_markup,
			 partner_key_markup, concierge_cost_allocation, currency, updated_by, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, now())
		ON CONFLICT (collective_id) DO UPDATE SET
			method                    = EXCLUDED.method,
			markup_multiplier         = EXCLUDED.markup_multiplier,
			collective_key_markup     = EXCLUDED.collective_key_markup,
			partner_key_markup        = EXCLUDED.partner_key_markup,
			concierge_cost_allocation = EXCLUDED.concierge_cost_allocation,
			currency                  = EXCLUDED.currency,
			updated_by                = EXCLUDED.updated_by,
			updated_at                = now()
		RETURNING `+billingPolicyCols,
		p.CollectiveID, p.Method, p.MarkupMultiplier, p.CollectiveKeyMarkup,
		p.PartnerKeyMarkup, p.ConciergeAllocation, p.Currency, ub))
}
