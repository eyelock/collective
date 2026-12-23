// ADR-0117 — true cost read surface. GET /v1/usage/cost returns the collective's
// real LLM spend rolled up by (vendor, model), summed from the llm_usage ledger.
// Visibility-only: the cost-distribution split (ADR-0033, flipped by 0118) is
// untouched here. Authorization is billing:read via the registry (ADR-0037) —
// the same gate as /v1/usage/distribution, RBAC authority in one place (ADR-0015).
//
// The handler depends on seams (costStore, collectiveResolver, svcclient.Caller)
// per ADR-0030 so its authz/dispatch/error branches are unit-tested; only the raw
// SQL in pgxCostStore is left to the E2E.
package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

// vendorModelCost is the spend for one (vendor, model) over the window. Cost is
// the summed snapshot computed_cost; UnpricedCalls counts rows with no
// price-book match (priced_at IS NULL) so a zero cost reads as "unknown rate",
// never a fabricated free figure (ADR-0117 §3).
type vendorModelCost struct {
	Vendor           string  `json:"vendor"`
	Model            string  `json:"model"`
	Calls            int64   `json:"calls"`
	InputTokens      int64   `json:"input_tokens"`
	CacheWriteTokens int64   `json:"cache_write_tokens"`
	CacheReadTokens  int64   `json:"cache_read_tokens"`
	OutputTokens     int64   `json:"output_tokens"`
	Cost             float64 `json:"cost"`
	Currency         string  `json:"currency"`
	UnpricedCalls    int64   `json:"unpriced_calls"`
}

// costResult is the GET /v1/usage/cost response.
type costResult struct {
	Currency      string            `json:"currency"`
	TotalCalls    int64             `json:"total_calls"`
	TotalCost     float64           `json:"total_cost"`
	ByVendorModel []vendorModelCost `json:"by_vendor_model"`
}

// summariseCost is the pure rollup: totals across the per-(vendor,model) rows.
// Everything is USD today, but if rows ever carry differing currencies (multi-
// vendor under ADR-0119) the summed TotalCost is meaningless — so we flag it as
// "MIXED" rather than stamp the blended figure with one arbitrary currency
// label (the old last-wins behaviour, which silently lied about the unit).
func summariseCost(rows []vendorModelCost) costResult {
	out := costResult{Currency: "USD", ByVendorModel: rows}
	seen := ""
	for _, r := range rows {
		out.TotalCalls += r.Calls
		out.TotalCost += r.Cost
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

// parseSince reads an optional ?since=YYYY-MM-DD lower bound; a missing or
// malformed value means "no lower bound" (zero time → no filter).
func parseSince(s string) time.Time {
	if s == "" {
		return time.Time{}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return time.Time{}
	}
	return t
}

// costStore is the data-access seam for the llm_usage rollup.
type costStore interface {
	CostByVendorModel(ctx context.Context, collectiveID string, since time.Time) ([]vendorModelCost, error)
}

// costAPI wires the GET /v1/usage/cost handler to its seams.
type costAPI struct {
	store       costStore
	registry    svcclient.Caller
	collectives collectiveResolver
	logger      *slog.Logger
}

func newCostAPI(store costStore, registry svcclient.Caller, collectives collectiveResolver, logger *slog.Logger) costAPI {
	return costAPI{store: store, registry: registry, collectives: collectives, logger: logger}
}

// handle serves GET /v1/usage/cost[?since=YYYY-MM-DD]: resolve collective →
// billing:read via the registry → roll up the ledger by (vendor, model).
func (a costAPI) handle(w http.ResponseWriter, r *http.Request) {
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

	rows, err := a.store.CostByVendorModel(r.Context(), cid, parseSince(r.URL.Query().Get("since")))
	if err != nil {
		a.logger.Error("cost query failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "cost query failed"})
		return
	}
	respondJSON(w, http.StatusOK, summariseCost(rows))
}
