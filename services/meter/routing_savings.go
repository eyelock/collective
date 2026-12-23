// ADR-0159 §6 (issue #505) — the routing-savings read surface. GET
// /v1/usage/routing-savings rolls the ledger's routed dispatches up per skill:
// served cost (a metered FACT, computed_cost — unchanged from ADR-0117) and a
// projected saving computed HERE, at read time, against the price book as of
// each row's occurred_at (priced_at semantics consistent with ADR-0118) —
// never stored, always reconstructable from the recorded counterfactual +
// estimator fields. Authorization mirrors /v1/usage/cost exactly: billing:read
// via the registry (ADR-0037/0015).
package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

// routingSavingRow is one skill's routed-dispatch rollup over the window.
// ServedCost is a FACT (the ledger's own computed_cost, summed). ProjectedSaving
// is a LABELLED PROJECTION — priced at read time against the counterfactual
// model, using the recorded (estimated, named) counterfactual output tokens.
// UnpricedRows counts rows whose counterfactual model has no matching
// price-book row (excluded from the saving sum, never fabricated as free).
type routingSavingRow struct {
	SkillID              string  `json:"skill_id"`
	SkillName            string  `json:"skill_name"`
	WorkspaceSlug        string  `json:"workspace_slug"`
	Calls                int64   `json:"calls"`
	ServedVendor         string  `json:"served_vendor"`
	ServedModel          string  `json:"served_model"`
	ServedCost           float64 `json:"served_cost"`
	CounterfactualVendor string  `json:"counterfactual_vendor"`
	CounterfactualModel  string  `json:"counterfactual_model"`
	Estimator            string  `json:"estimator"`
	ProjectedSaving      float64 `json:"projected_saving"`
	Currency             string  `json:"currency"`
	RoutingEvalID        string  `json:"routing_eval_id"`
	UnpricedRows         int64   `json:"unpriced_rows"`
}

// routingSavingsResult is the GET /v1/usage/routing-savings response.
type routingSavingsResult struct {
	Currency             string             `json:"currency"`
	TotalServedCost      float64            `json:"total_served_cost"`
	TotalProjectedSaving float64            `json:"total_projected_saving"`
	BySkill              []routingSavingRow `json:"by_skill"`
}

// summariseRoutingSavings is the pure rollup: totals across the per-skill
// rows. Mirrors summariseCost's MIXED-currency honesty (never blend a summed
// figure across currencies under one arbitrary label).
func summariseRoutingSavings(rows []routingSavingRow) routingSavingsResult {
	out := routingSavingsResult{Currency: "USD", BySkill: rows}
	seen := ""
	for _, r := range rows {
		out.TotalServedCost += r.ServedCost
		out.TotalProjectedSaving += r.ProjectedSaving
		c := r.Currency
		if c == "" {
			c = "USD"
		}
		switch {
		case seen == "":
			seen = c
			out.Currency = c
		case seen != c:
			out.Currency = "MIXED"
		}
	}
	return out
}

// routingSavingsStore is the data-access seam for the per-skill rollup.
type routingSavingsStore interface {
	RoutingSavingsBySkill(ctx context.Context, collectiveID string, since time.Time) ([]routingSavingRow, error)
}

// routingSavingsAPI wires the GET /v1/usage/routing-savings handler.
type routingSavingsAPI struct {
	store       routingSavingsStore
	registry    svcclient.Caller
	collectives collectiveResolver
	logger      *slog.Logger
}

func newRoutingSavingsAPI(store routingSavingsStore, registry svcclient.Caller, collectives collectiveResolver, logger *slog.Logger) routingSavingsAPI {
	return routingSavingsAPI{store: store, registry: registry, collectives: collectives, logger: logger}
}

// handle serves GET /v1/usage/routing-savings[?since=YYYY-MM-DD]: resolve
// collective → billing:read via the registry (same gate as /v1/usage/cost) →
// roll the ledger's routed dispatches up per skill.
func (a routingSavingsAPI) handle(w http.ResponseWriter, r *http.Request) {
	slug := collectiveSlugFromContext(r.Context())
	cid, err := a.collectives.resolve(r.Context(), slug)
	if err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "collective_id: " + err.Error()})
		return
	}
	caller := callerFromContext(r.Context())
	bearer := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")

	allowed, err := checkBillingRead(r.Context(), a.registry, bearer, caller, cid)
	if err != nil {
		a.logger.Error("billing authz check failed", "err", err)
		respondJSON(w, http.StatusBadGateway, map[string]string{"status": "error", "reason": "authorization check failed"})
		return
	}
	if !allowed {
		respondJSON(w, http.StatusForbidden, map[string]string{"status": "denied", "reason": "missing permission: billing:read"})
		return
	}

	rows, err := a.store.RoutingSavingsBySkill(r.Context(), cid, parseSince(r.URL.Query().Get("since")))
	if err != nil {
		a.logger.Error("routing savings query failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "routing savings query failed"})
		return
	}
	respondJSON(w, http.StatusOK, summariseRoutingSavings(rows))
}
