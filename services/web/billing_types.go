// Shared cost/usage decoding helpers + types. These outlived the old /billing
// and /billing/policy handlers (retired into the unified /costs page) because
// they are still used by the Costs surface (handlers_costs.go), the admin
// console's live per-Partner split (handlers_admin.go), and the recognition
// signals read (handlers_recognition.go).
//
// Data shapes mirror the upstream JSON:
//   - meter /v1/usage        → {results:[{interaction_count,status,...}]}
//   - meter /v1/usage/distribution → {method,markup_multiplier,collective_key_markup,
//     partner_key_markup,concierge_cost_allocation,currency,total_interactions,
//     total_cost,total_true_cost,partners:[{username,partner_id,interactions,
//     cost,true_cost}]} (true cost, ADR-0118)
//   - registry /v1/billing/policy → {method,markup_multiplier,collective_key_markup,
//     partner_key_markup,concierge_cost_allocation,currency,updated_by}
package main

import (
	"encoding/json"
	"io"
)

// BillingFilters carries the granular usage explorer's date + name filters.
type BillingFilters struct {
	Since, To, Caller, Agent string
}

// BillingPolicy is the cost-distribution policy (registry /v1/billing/policy).
// Each key_source is a billable bucket with its own markup (ADR-0118).
type BillingPolicy struct {
	Method              string
	MarkupMultiplier    float64
	CollectiveKeyMarkup float64
	PartnerKeyMarkup    float64
	ConciergeAllocation string
	Currency            string
	UpdatedBy           string
}

// Distribution is the meter's live per-Partner true-cost split (/v1/usage/distribution,
// ADR-0118). TotalCost is the billed amount; TotalTrueCost is the raw vendor cost
// (Σ computed_cost) — they differ when collective/partner BYOK usage bills below
// its true cost.
type Distribution struct {
	Method              string
	MarkupMultiplier    float64
	CollectiveKeyMarkup float64
	PartnerKeyMarkup    float64
	ConciergeAllocation string
	Currency            string
	TotalInteractions   int64
	TotalCost           float64
	TotalTrueCost       float64
	UnpricedCalls       int64
	Partners            []map[string]any
	// The part of the totals no Partner row carries.
	UnattributedCost     float64
	UnattributedTrueCost float64
}

// decodeResults pulls the `results` array out of a meter JSON response.
func decodeResults(body io.Reader) []map[string]any {
	parsed := map[string]any{}
	_ = json.NewDecoder(body).Decode(&parsed)
	out := []map[string]any{}
	if arr, ok := parsed["results"].([]any); ok {
		for _, row := range arr {
			if m, ok := row.(map[string]any); ok {
				out = append(out, m)
			}
		}
	}
	return out
}

func decodeBillingPolicy(body []byte) BillingPolicy {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	return BillingPolicy{
		Method:              strFromAny(m["method"]),
		MarkupMultiplier:    floatFromAny(m["markup_multiplier"]),
		CollectiveKeyMarkup: floatFromAny(m["collective_key_markup"]),
		PartnerKeyMarkup:    floatFromAny(m["partner_key_markup"]),
		ConciergeAllocation: strFromAny(m["concierge_cost_allocation"]),
		Currency:            strFromAny(m["currency"]),
		UpdatedBy:           strFromAny(m["updated_by"]),
	}
}

func decodeDistribution(body []byte) Distribution {
	var m map[string]any
	_ = json.Unmarshal(body, &m)
	d := Distribution{
		Method:              strFromAny(m["method"]),
		MarkupMultiplier:    floatFromAny(m["markup_multiplier"]),
		CollectiveKeyMarkup: floatFromAny(m["collective_key_markup"]),
		PartnerKeyMarkup:    floatFromAny(m["partner_key_markup"]),
		ConciergeAllocation: strFromAny(m["concierge_cost_allocation"]),
		Currency:            strFromAny(m["currency"]),
		TotalInteractions:   int64FromAny(m["total_interactions"], 0),
		TotalCost:           floatFromAny(m["total_cost"]),
		TotalTrueCost:       floatFromAny(m["total_true_cost"]),
		UnpricedCalls:       int64FromAny(m["unpriced_calls"], 0),

		UnattributedCost:     floatFromAny(m["unattributed_cost"]),
		UnattributedTrueCost: floatFromAny(m["unattributed_true_cost"]),
	}
	if arr, ok := m["partners"].([]any); ok {
		for _, p := range arr {
			if pm, ok := p.(map[string]any); ok {
				d.Partners = append(d.Partners, pm)
			}
		}
	}
	return d
}

func defaultStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func int64FromAny(v any, def int64) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int:
		return int64(x)
	case int64:
		return x
	}
	return def
}

func strFromAny(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func floatFromAny(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}
