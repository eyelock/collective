// routing_counterfactual.go — ADR-0159 §6 (issue #505): the output-token
// estimator for a routed dispatch's projected saving. The served cost is a
// metered FACT (llm_usage.computed_cost, untouched); the counterfactual
// model's cost is an ESTIMATE, because a model that never served the request
// has no measured output length — different models produce different-length
// answers for the same input. This file picks that estimate and names the
// estimator that produced it, so the number is reconstructable, never magic.
package main

import "context"

// Estimator names — recorded alongside the estimate itself so a displayed
// projection is always reconstructable, per the ADR's honesty requirement.
const (
	estimatorSkillHistoricalMean = "skill_historical_mean"
	estimatorServedOutputProxy   = "served_output_proxy"
)

// routingEstimatorStore reads the skill's own output-token history on a given
// model from llm_usage — both eval rows (Silver/Gold runs already land there
// with skill_id set) and any prior real serves. A read-only seam so the
// selection logic is unit-tested without Postgres (ADR-0036).
type routingEstimatorStore interface {
	// HistoricalMeanOutputTokens returns the mean output_tokens across every
	// llm_usage row for this (skillID, model) pair, and whether any row was
	// found at all (a skill with zero prior history on the counterfactual
	// model — the common case for a newly-routed skill — has found=false).
	HistoricalMeanOutputTokens(ctx context.Context, skillID, model string) (tokens int64, found bool, err error)
}

// selectOutputEstimator picks the counterfactual output-token estimate and
// names the estimator (ADR-0159 §6): the skill's own historical mean on the
// counterfactual model when any exists, otherwise the HONEST fallback — the
// just-served output-token count, its estimator name saying plainly that it's
// a proxy, not a real measurement of the counterfactual model. Pure.
func selectOutputEstimator(historicalMean int64, historicalFound bool, servedOutputTokens int64) (tokens int64, estimator string) {
	if historicalFound {
		return historicalMean, estimatorSkillHistoricalMean
	}
	return servedOutputTokens, estimatorServedOutputProxy
}

// counterfactualEstimate computes the (tokens, estimator) pair for a routed
// dispatch. Best-effort: a store error degrades to the served-output fallback
// rather than failing the interaction — metering must never block a real
// dispatch (the same posture emitLLMUsage's caller already takes).
func (s *server) counterfactualEstimate(ctx context.Context, skillID, model string, servedOutputTokens int64) (tokens int64, estimator string) {
	if s.routingEstimator == nil {
		return selectOutputEstimator(0, false, servedOutputTokens)
	}
	mean, found, err := s.routingEstimator.HistoricalMeanOutputTokens(ctx, skillID, model)
	if err != nil {
		s.logger.Debug("routing counterfactual: historical mean lookup failed", "skill_id", skillID, "model", model, "err", err)
		return selectOutputEstimator(0, false, servedOutputTokens)
	}
	return selectOutputEstimator(mean, found, servedOutputTokens)
}
