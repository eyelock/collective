// Billing cost-distribution policy API (Phase 3 C6, FR46, ADR-0033).
//
// Two collective-scoped endpoints over the single cost_distribution_policy
// row per collective:
//
//	GET /v1/billing/policy   — read the policy           (billing:read)
//	PUT /v1/billing/policy   — configure the policy      (billing:configure)
//
// collective_id is never in the URL (ADR-0021) — it's resolved from the
// forwarded JWT. Authorization is by permission slug at collective scope
// (ADR-0015); the scope_id for a collective-scoped grant is the collective's
// own id, matching the collective.admin seed in ADR-0033.
package main

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/jackc/pgx/v5"
)

// validBillingMethods is the closed set the schema CHECK also enforces; we
// validate here too so a bad request is a clean 400, not a 500 from the DB.
var validBillingMethods = map[string]bool{
	"even":               true,
	"usage_proportional": true,
	"agent_owner":        true,
}

// validConciergeAllocations is the closed set the schema CHECK also enforces.
var validConciergeAllocations = map[string]bool{"even": true, "per_caller": true}

// defaultBillingPolicy is what an unconfigured collective reports: the cost-
// sharing co-op defaults (pass-through platform cost markup 1.0, nothing billed
// for collective/partner BYOK, concierge pool shared evenly — ADR-0118). Returned
// from GET instead of a 404 so clients always get a well-formed policy.
func defaultBillingPolicy(collectiveID string) CostDistributionPolicy {
	return CostDistributionPolicy{
		CollectiveID:        collectiveID,
		Method:              "usage_proportional",
		MarkupMultiplier:    1.0,
		CollectiveKeyMarkup: 0.0,
		PartnerKeyMarkup:    0.0,
		ConciergeAllocation: "even",
		Currency:            "USD",
	}
}

// GET /v1/billing/policy
func (s *server) handleGetBillingPolicy(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "billing:read", ScopeCollective, cid) {
		return
	}
	p, err := s.billing.GetPolicy(r.Context(), cid)
	if errors.Is(err, pgx.ErrNoRows) {
		respondJSON(w, http.StatusOK, defaultBillingPolicy(cid))
		return
	}
	if err != nil {
		s.logger.Error("get billing policy failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "lookup failed"})
		return
	}
	respondJSON(w, http.StatusOK, p)
}

// billingPolicyRequest is the PUT body (ADR-0118). MarkupMultiplier is a pointer
// so an omitted field keeps the pass-through default (1.0) rather than billing
// nothing; collective/partner markups default to 0 when omitted.
type billingPolicyRequest struct {
	Method              string   `json:"method"`
	MarkupMultiplier    *float64 `json:"markup_multiplier"`
	CollectiveKeyMarkup float64  `json:"collective_key_markup"`
	PartnerKeyMarkup    float64  `json:"partner_key_markup"`
	ConciergeAllocation string   `json:"concierge_cost_allocation"`
	Currency            string   `json:"currency"`
}

// PUT /v1/billing/policy
func (s *server) handlePutBillingPolicy(w http.ResponseWriter, r *http.Request) {
	cid := s.requireCollective(w, r)
	if cid == "" {
		return
	}
	caller := s.requireCaller(w, r)
	if caller == "" {
		return
	}
	if !s.requirePermission(w, r, cid, caller, "billing:configure", ScopeCollective, cid) {
		return
	}

	var req billingPolicyRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		respondJSON(w, http.StatusBadRequest, map[string]string{"status": "error", "reason": "invalid JSON"})
		return
	}
	if !validBillingMethods[req.Method] {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "method must be one of even|usage_proportional|agent_owner",
		})
		return
	}
	markup := 1.0 // pass-through default when omitted (ADR-0118 §2)
	if req.MarkupMultiplier != nil {
		markup = *req.MarkupMultiplier
	}
	for _, m := range []float64{markup, req.CollectiveKeyMarkup, req.PartnerKeyMarkup} {
		if m < 0 {
			respondJSON(w, http.StatusBadRequest, map[string]string{
				"status": "error", "reason": "markups must not be negative",
			})
			return
		}
	}
	concierge := req.ConciergeAllocation
	if concierge == "" {
		concierge = "even"
	}
	if !validConciergeAllocations[concierge] {
		respondJSON(w, http.StatusBadRequest, map[string]string{
			"status": "error", "reason": "concierge_cost_allocation must be even or per_caller",
		})
		return
	}
	currency := req.Currency
	if currency == "" {
		currency = "USD"
	}

	p, err := s.billing.UpsertPolicy(r.Context(), CostDistributionPolicy{
		CollectiveID:        cid,
		Method:              req.Method,
		MarkupMultiplier:    markup,
		CollectiveKeyMarkup: req.CollectiveKeyMarkup,
		PartnerKeyMarkup:    req.PartnerKeyMarkup,
		ConciergeAllocation: concierge,
		Currency:            currency,
		UpdatedBy:           caller,
	})
	if err != nil {
		s.logger.Error("upsert billing policy failed", "err", err)
		respondJSON(w, http.StatusInternalServerError, map[string]string{"status": "error", "reason": "save failed"})
		return
	}
	respondJSON(w, http.StatusOK, p)
}
