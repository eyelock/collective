// The cost of an eval run (ADR-0156 §4): one dollar estimate before it starts,
// the code that ties a start to the estimate the member saw, and the actual
// cost after it, read from the usage ledger (ADR-0117). Nothing here knows about
// skills, so an agent's eval run can use the same step.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// How the amount of an estimate, or an actual cost, stands.
	costEstimated  = "estimated"
	costNoPriceSet = "no_price_set" // a model has no price: never shown as $0
	costFinal      = "final"
	costPending    = "pending" // the ledger has not recorded every call yet
	costUnknown    = "not_recorded"

	// What the tokens of an estimate come from.
	basisLength  = "length"   // the length of what is sent, and the full answer allowance
	basisLastRun = "last_run" // the last run's tokens per case, on the same models
)

// evalTokens is the four billed token buckets of one or more calls.
type evalTokens struct {
	Input, CacheWrite, CacheRead, Output float64
}

// evalPrice is a price-book rate in USD per million tokens.
type evalPrice struct {
	Input, CacheWrite, CacheRead, Output float64
}

func (p evalPrice) cost(t evalTokens) float64 {
	return (p.Input*t.Input + p.CacheWrite*t.CacheWrite + p.CacheRead*t.CacheRead + p.Output*t.Output) / 1e6
}

type pricedModel struct {
	Vendor string `json:"vendor"`
	Model  string `json:"model"`
}

// evalRunCost is what a run actually cost.
type evalRunCost struct {
	Status    string   `json:"status"` // final | pending | no_price_set | not_recorded
	ActualUSD *float64 `json:"actual_usd"`
}

// evalCostStore is the persistence seam for prices and per-run usage.
type evalCostStore interface {
	// EvalPrice is the rate in force now, matched as the ledger matches it.
	// found is false when the model has no price in USD.
	EvalPrice(ctx context.Context, vendor, model string) (evalPrice, bool, error)
	// LastRunTokens is the tokens per case of the subject's last run of kind
	// on this model whose calls all answered. found is false without one.
	LastRunTokens(ctx context.Context, collectiveID, skillID, kind string, m pricedModel) (evalTokens, bool, error)
	// AddRunCalls records model calls made for a run, and how many of them got
	// no answer.
	AddRunCalls(ctx context.Context, runID string, calls, failed int) error
	// RunCosts is the actual cost of each run, by run id.
	RunCosts(ctx context.Context, collectiveID string, runIDs []string) (map[string]evalRunCost, error)
}

// estimateAmount prices tokens on one model: nil with costNoPriceSet when the
// model has no price.
func (s *server) estimateAmount(ctx context.Context, m pricedModel, t evalTokens) (*float64, string, error) {
	if s.evalCosts == nil {
		return nil, costNoPriceSet, nil
	}
	p, found, err := s.evalCosts.EvalPrice(ctx, m.Vendor, m.Model)
	if err != nil {
		return nil, "", err
	}
	if !found {
		return nil, costNoPriceSet, nil
	}
	v := p.cost(t)
	return &v, costEstimated, nil
}

// runStart is what a member sends to accept an estimate when starting a run.
type runStart struct {
	EstimateCode string `json:"estimate_code"`
	// MaxCost refuses a run whose estimate is higher or not known.
	MaxCost maxCost `json:"max_cost_usd"`
}

// maxCost is the optional max_cost_usd of a run request. A value that is not a
// number of zero or more is kept as invalid, so that it refuses the run rather
// than starting one with no maximum.
type maxCost struct {
	usd     *float64
	invalid bool
}

func (m *maxCost) UnmarshalJSON(b []byte) error {
	var v *float64
	if err := json.Unmarshal(b, &v); err != nil || (v != nil && *v < 0) {
		*m = maxCost{invalid: true}
		return nil
	}
	*m = maxCost{usd: v}
	return nil
}

const maxCostInvalid = "The run didn't start: max_cost_usd must be a number of dollars, 0 or more."

const (
	unknownRuntimeCost = "the agent's answers come from a Partner's own runtime, whose cost is not known"
	noPriceCost        = "no price is set for the model "
)

// over says why an estimate doesn't pass the maximum, or "". A nil amount is an
// estimate that is not known; unknown says why.
func (m maxCost) over(amount *float64, unknown ...string) string {
	switch {
	case m.usd == nil:
		return ""
	case amount == nil:
		return "The run didn't start: it has a maximum cost, and the estimate is not known: " + strings.Join(unknown, "; ") + "."
	case *amount > *m.usd:
		return fmt.Sprintf("The run didn't start: the estimate, $%s, is over the maximum, $%s.", dollars(*amount), dollars(*m.usd))
	}
	return ""
}

// dollars shows an amount to a millionth of a dollar.
func dollars(v float64) string {
	return strconv.FormatFloat(math.Round(v*1e6)/1e6, 'f', -1, 64)
}

// evalEstimateCode is the short code for what an estimate was made from. A
// change of the suite, a model or the payer changes it.
func evalEstimateCode(parts ...any) string {
	b, _ := json.Marshal(parts)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:6])
}

// tokensForText is a rough count, about four characters a token.
func tokensForText(parts ...string) float64 {
	n := 0
	for _, p := range parts {
		n += len(p)
	}
	return float64((n + 3) / 4)
}

// runCostOf turns a run's ledger rows into what it cost. calls is what the run
// recorded it made; nil for a run from before that was recorded.
func runCostOf(calls *int, rows, unpriced int, sum float64) evalRunCost {
	switch {
	case calls == nil:
		return evalRunCost{Status: costUnknown}
	case rows < *calls:
		return evalRunCost{Status: costPending}
	case unpriced > 0:
		return evalRunCost{Status: costNoPriceSet}
	}
	return evalRunCost{Status: costFinal, ActualUSD: &sum}
}

// pgxEvalCostStore is the Postgres-backed evalCostStore.
type pgxEvalCostStore struct{ pool *pgxpool.Pool }

// EvalPrice matches as insertLLMUsageSQL in the logger does: the exact model,
// else the longest base it extends, newest rate first.
func (s pgxEvalCostStore) EvalPrice(ctx context.Context, vendor, model string) (evalPrice, bool, error) {
	var p evalPrice
	var currency string
	err := s.pool.QueryRow(ctx, `
		SELECT input_per_mtok::float8, cache_write_per_mtok::float8,
		       cache_read_per_mtok::float8, output_per_mtok::float8, currency
		FROM llm_price_book
		WHERE vendor = $1
		  AND ($2 = model OR $2 LIKE model || '-%')
		  AND effective_from <= now()
		ORDER BY ($2 = model) DESC, length(model) DESC, effective_from DESC
		LIMIT 1`, vendor, model,
	).Scan(&p.Input, &p.CacheWrite, &p.CacheRead, &p.Output, &currency)
	if errors.Is(err, pgx.ErrNoRows) {
		return evalPrice{}, false, nil
	}
	if err != nil {
		return evalPrice{}, false, err
	}
	return p, currency == "USD", nil
}

func (s pgxEvalCostStore) LastRunTokens(ctx context.Context, collectiveID, skillID, kind string, m pricedModel) (evalTokens, bool, error) {
	var t evalTokens
	err := s.pool.QueryRow(ctx, `
		WITH last AS (
			SELECT e.id, e.usage_calls,
			       -- a Bronze run is one case and stores no case rows
			       GREATEST((SELECT count(*) FROM skill_eval_cases c WHERE c.eval_id = e.id AND NOT c.skipped), 1) AS cases
			FROM skill_evals e
			WHERE e.collective_id = $1 AND e.skill_id = $2 AND e.kind = $3 AND e.vendor = $4
			  -- a Bronze run stores the vendor's name, which may be a dated
			  -- snapshot of the model asked for
			  AND (e.model = $5 OR (starts_with(e.model, $5::text || '-')
			       AND substr(e.model, length($5::text) + 2) ~ '^([0-9]{8}|[0-9]{4}-[0-9]{2}-[0-9]{2})$'))
			  AND e.status IN ('passed', 'failed') AND e.usage_calls > 0 AND e.failed_calls = 0
			ORDER BY e.created_at DESC
			LIMIT 1
		)
		SELECT sum(u.input_tokens)::float8 / l.cases, sum(u.cache_write_tokens)::float8 / l.cases,
		       sum(u.cache_read_tokens)::float8 / l.cases, sum(u.output_tokens)::float8 / l.cases
		FROM last l JOIN llm_usage u ON u.eval_run_id = l.id AND u.collective_id = $1
		GROUP BY l.id, l.cases, l.usage_calls
		HAVING count(*) >= l.usage_calls`,
		collectiveID, skillID, kind, m.Vendor, m.Model,
	).Scan(&t.Input, &t.CacheWrite, &t.CacheRead, &t.Output)
	if errors.Is(err, pgx.ErrNoRows) {
		return evalTokens{}, false, nil
	}
	if err != nil {
		return evalTokens{}, false, err
	}
	return t, true, nil
}

func (s pgxEvalCostStore) AddRunCalls(ctx context.Context, runID string, calls, failed int) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE skill_evals
		SET usage_calls = COALESCE(usage_calls, 0) + $2, failed_calls = COALESCE(failed_calls, 0) + $3
		WHERE id = $1`, runID, calls, failed)
	return err
}

func (s pgxEvalCostStore) RunCosts(ctx context.Context, collectiveID string, runIDs []string) (map[string]evalRunCost, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT e.id::text, e.usage_calls, count(u.id),
		       count(u.id) FILTER (WHERE u.priced_at IS NULL OR u.currency <> 'USD'),
		       COALESCE(sum(u.computed_cost), 0)::float8
		FROM skill_evals e
		LEFT JOIN llm_usage u ON u.eval_run_id = e.id AND u.collective_id = e.collective_id
		WHERE e.collective_id = $1 AND e.id = ANY($2::uuid[])
		GROUP BY e.id, e.usage_calls`, collectiveID, runIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]evalRunCost{}
	for rows.Next() {
		var id string
		var calls *int
		var n, unpriced int
		var sum float64
		if err := rows.Scan(&id, &calls, &n, &unpriced, &sum); err != nil {
			return nil, err
		}
		out[id] = runCostOf(calls, n, unpriced, sum)
	}
	return out, rows.Err()
}
