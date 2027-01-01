// Costs — the single, role-aware cost surface for the collective. Consolidates
// what used to be three scattered places (the /billing usage explorer, the
// /billing/policy distribution editor, and the admin "Billing & activity" tab)
// into one page whose contents flex with the viewer's role.
//
//	GET  /costs              — the page. Everyone sees the shared summary + their
//	                           own cost; Collective Admins additionally see the
//	                           per-Partner breakdown, the policy editor, and the
//	                           detailed usage explorer.
//	GET  /costs/data         — htmx target for the admin detailed-usage filters
//	                           (the same fragment the old /billing/data served).
//	GET  /costs/download     — CSV passthrough for the admin detailed-usage view.
//	POST /costs/policy       — update the cost-distribution policy (admin).
//
// The visibility rule (non-negotiable):
//   - Every Partner sees the collective TOTAL spend + the distribution
//     method/currency (shared transparency) + their OWN cost.
//   - A Partner must NOT see another individual Partner's cost — UNLESS they are
//     a Collective Admin, who sees the per-Partner breakdown, can edit the
//     policy, and gets the detailed usage explorer.
//
// web holds no RBAC of its own. The admin sections render only when
// .Me.IsCollectiveAdmin (probed once at login, ADR-0042); the policy editor
// additionally reflects the registry's billing:read / billing:configure 200/403
// (ADR-0015/0035) — a 403 collapses the editor to read-only / hidden.
package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/eyelock/collective/libs/svcclient"
	"github.com/eyelock/collective/libs/usagequery"
)

type CostsPage struct {
	basePage

	// ── Shared summary (everyone) ──────────────────────────────────────────
	HasDist  bool         // meter /v1/usage/distribution answered
	Dist     Distribution // collective-wide totals + per-Partner split (split admin-gated in the template)
	DistNote string       // soft note when the distribution endpoint is unavailable

	// EvalPayer is who pays for eval runs (ADR-0156 §4); everyone sees it.
	EvalPayer string

	// ── Your costs (everyone) ──────────────────────────────────────────────
	YourInteractions int64
	YourCost         float64 // billed (your share after per-key-source markups)
	YourTrueCost     float64 // raw vendor cost incl. your own BYOK/collective usage
	YourCurrency     string  // currency for your-cost figure (mirrors the policy/dist currency)
	YourUnpriced     int64   // your calls on models with no price
	HasYourCost      bool    // a usable own-cost card was computed

	// ── Per-Partner breakdown / detailed usage (ADMIN ONLY) ─────────────────
	// The breakdown comes from the meter distribution (.Dist, gated in the
	// template). The cost-distribution POLICY is read-only on /costs (shown from
	// .Dist); its editor moved to Collective admin → Cost policy (ADR-0073).

	// Detailed usage explorer (the old /billing) — admin section.
	Detail CostsDetail

	// ── True LLM cost (ADMIN ONLY) — ADR-0117 ──────────────────────────────
	// Real token spend rolled up by (vendor, model) from the llm_usage ledger,
	// distinct from the interaction-count proxy distribution above. billing:read.
	TrueCost TrueCostView

	// ── Routing savings (ADMIN ONLY) — ADR-0159 §6 ─────────────────────────
	// Routed dispatches rolled up per skill: served cost (fact) + a labelled
	// projected saving. billing:read, same gate as TrueCost.
	RoutingSavings RoutingSavingsView
}

// CostsDetail backs the admin-only detailed usage explorer (the former /billing
// granular table + filters + group-by + CSV). Mirrors the old BillingPage shape
// so the filter fragment can be lifted wholesale.
type CostsDetail struct {
	Filters       BillingFilters
	GroupBy       string
	TotalCount    int64
	OKCount       int64
	Denied        int64
	Rows          []map[string]any
	CallerOptions []NameOption // collective members (value = partner_id)
	AgentOptions  []NameOption // agents (value = agent_id)
	Error         string
}

// handleBillingRedirect keeps the retired /billing and /billing/policy URLs
// alive as muscle-memory redirects to the unified /costs page (remove-don't-
// deprecate). A permanent redirect so caches/bookmarks update.
func (s *server) handleBillingRedirect(w http.ResponseWriter, r *http.Request) {
	http.Redirect(w, r, "/costs", http.StatusMovedPermanently)
}

func (s *server) handleCosts(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	admin := sess != nil && sess.IsCollectiveAdmin

	page := CostsPage{
		basePage: basePage{Title: "Costs", Me: sess, Section: "costs"},
	}

	// ── Shared summary: the collective-wide distribution (everyone). ─────────
	// /v1/usage/distribution is the one read that carries the totals AND each Partner's
	// row. We keep the whole thing on the page; the per-Partner table is gated to
	// admins in the template (a non-admin render never emits another Partner's
	// row — see TestHandleCosts_nonAdminPrivacy).
	if dbody, dstatus, derr := s.meterCall(r.Context(), http.MethodGet, "/v1/usage/distribution", nil,
		svcclient.Identity{Bearer: sess.AccessToken}); derr == nil && dstatus == http.StatusOK {
		page.HasDist = true
		page.Dist = decodeDistribution(dbody)
		page.YourCurrency = page.Dist.Currency
	} else {
		page.DistNote = "The collective summary isn't available yet — the metering distribution endpoint may not be deployed, or there's no usage recorded."
	}

	// ── Your costs (everyone): your own interaction count + cost. ────────────
	s.fillYourCost(r, sess, &page)
	page.EvalPayer = s.evalPayerSetting(r, sess)

	// ── Admin sections: per-Partner breakdown (from .Dist, gated in template) +
	//    policy editor + detailed usage explorer. Only loaded for an admin. ───
	if admin {
		s.fillCostsDetail(r, sess, &page)
		s.fillTrueCost(r, sess, &page)
		s.fillRoutingSavings(r, sess, &page)
	}

	s.render(w, "costs.html", page)
}

// fillYourCost computes the caller's OWN interaction count + cost. It prefers the
// caller's row out of the already-fetched distribution (authoritative, applies
// the configured method), and otherwise falls back to summing the caller-scoped
// meter usage × the unit cost. Best-effort: a miss just leaves HasYourCost false
// and the card shows a gentle empty state.
func (s *server) fillYourCost(r *http.Request, sess *session, page *CostsPage) {
	// 1) Authoritative path: my row in the distribution split (billed + true cost).
	if page.HasDist {
		for _, p := range page.Dist.Partners {
			if str(p["partner_id"]) == sess.PartnerID {
				page.YourInteractions = int64FromAny(p["interactions"], 0)
				page.YourCost = floatFromAny(p["cost"])
				page.YourTrueCost = floatFromAny(p["true_cost"])
				page.YourUnpriced = int64FromAny(p["unpriced_calls"], 0)
				page.HasYourCost = true
				return
			}
		}
	}

	// 2) Fallback: caller-scoped interaction count when there's no distribution
	// row yet (e.g. the endpoint isn't deployed). We can show your volume, but not
	// a cost — true cost requires the ledger (there's no per-interaction price to
	// multiply), so the cost figure stays zero rather than being fabricated.
	q := url.Values{usagequery.Partner: []string{sess.PartnerID}, "collective_id": []string{sess.CollectiveID}}
	body, status, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil || status != http.StatusOK {
		return
	}
	var total int64
	for _, row := range decodeResults(bytes.NewReader(body)) {
		total += int64FromAny(row["interaction_count"], 0)
	}
	page.YourInteractions = total
	page.HasYourCost = true
}

// loadBillingPolicy fetches the cost-distribution policy from the registry for
// the Collective admin "Cost policy" editor (ADR-0073: editing cost distribution
// is a governance action, so it lives in the admin console, not the role-aware
// /costs page). The registry gates it (billing:read to view, billing:configure
// to change); a 403 means the admin may view figures but not edit — canEdit is
// false and the policy comes back empty, so the caller seeds display values from
// the live distribution. The /costs Distribution tab shows these values
// read-only; only this editor mutates them.
func (s *server) loadBillingPolicy(r *http.Request, sess *session) (policy BillingPolicy, canEdit bool, errMsg string) {
	body, status, err := s.registryCall(r.Context(), sess, http.MethodGet, "/v1/billing/policy", nil)
	switch {
	case err != nil:
		return BillingPolicy{}, false, "Policy unavailable: " + err.Error()
	case status == http.StatusForbidden:
		return BillingPolicy{}, false, ""
	case status != http.StatusOK:
		return BillingPolicy{}, false, fmt.Sprintf("Policy fetch failed (%d).", status)
	default:
		return decodeBillingPolicy(body), true, ""
	}
}

// costsFilters reads the explorer's filters from the web's own query string.
func costsFilters(r *http.Request) BillingFilters {
	q := r.URL.Query()
	return BillingFilters{
		Since:  q.Get("since"),
		To:     q.Get("to"),
		Caller: q.Get("caller"),
		Agent:  q.Get("agent"),
	}
}

// setUsageFilters adds the set filters to a meter /v1/usage query, under the
// meter's parameter names: the explorer's "caller" is the meter's "partner".
func setUsageFilters(q url.Values, f BillingFilters) {
	for k, v := range map[string]string{
		usagequery.Since:   f.Since,
		usagequery.To:      f.To,
		usagequery.Partner: f.Caller,
		usagequery.Agent:   f.Agent,
	} {
		if v != "" {
			q.Set(k, v)
		}
	}
}

// fillCostsDetail loads the admin-only granular usage explorer (the old
// /billing). Same query shape, same group-by + filters, same name-not-UUID
// caller/agent option lists.
func (s *server) fillCostsDetail(r *http.Request, sess *session, page *CostsPage) {
	page.Detail.GroupBy = defaultStr(r.URL.Query().Get("group_by"), "agent")
	page.Detail.Filters = costsFilters(r)
	page.Detail.CallerOptions = s.peopleOptions(r.Context(), sess)
	page.Detail.AgentOptions = s.agentOptions(r.Context(), sess)
	s.fillCostsDetailData(r, sess, &page.Detail)
}

// VendorModelCostRow is one (vendor, model) spend line from the meter's
// /v1/usage/cost (ADR-0117).
type VendorModelCostRow struct {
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

// TrueCostView backs the admin-only true-cost panel: real LLM spend by
// (vendor, model) from the llm_usage ledger (ADR-0117), distinct from the
// interaction-count proxy distribution shown above.
type TrueCostView struct {
	Has        bool
	Currency   string               `json:"currency"`
	TotalCalls int64                `json:"total_calls"`
	TotalCost  float64              `json:"total_cost"`
	Rows       []VendorModelCostRow `json:"by_vendor_model"`
	Note       string
}

// UnpricedCalls totals the calls with no price across the rows.
func (t TrueCostView) UnpricedCalls() (n int64) {
	for _, r := range t.Rows {
		n += r.UnpricedCalls
	}
	return n
}

// fillTrueCost loads the admin true-cost rollup from the meter (billing:read
// gated). Best-effort: an empty ledger or undeployed endpoint just shows a note.
func (s *server) fillTrueCost(r *http.Request, sess *session, page *CostsPage) {
	body, status, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage/cost", nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil || status != http.StatusOK {
		page.TrueCost.Note = "True LLM cost isn't available yet — the ledger may be empty or the endpoint isn't deployed."
		return
	}
	var tc TrueCostView
	if json.Unmarshal(body, &tc) == nil {
		tc.Has = true
		page.TrueCost = tc
	}
}

// RoutingSavingRow is one skill's routed-dispatch rollup (ADR-0159 §6):
// served cost is a metered fact; ProjectedSaving is a labelled projection,
// reconstructable from the counterfactual model + estimator recorded
// alongside it — the template must always label it "projected saving",
// never a bare "saving" (the honesty requirement this whole slice exists for).
type RoutingSavingRow struct {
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

// RoutingSavingsView backs the admin-only Routing section of the Costs tab.
type RoutingSavingsView struct {
	Has                  bool
	Currency             string             `json:"currency"`
	TotalServedCost      float64            `json:"total_served_cost"`
	TotalProjectedSaving float64            `json:"total_projected_saving"`
	BySkill              []RoutingSavingRow `json:"by_skill"`
	Note                 string
}

// fillRoutingSavings loads the admin-only per-skill routing-savings rollup
// from the meter (billing:read gated, same as TrueCost). Best-effort: a
// collective with no routed dispatches — the common case, since routing is
// opt-in per skill — just shows an empty state, zero change from before this
// slice (the acceptance criteria's "non-routed collectives see zero change").
func (s *server) fillRoutingSavings(r *http.Request, sess *session, page *CostsPage) {
	body, status, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage/routing-savings", nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil || status != http.StatusOK {
		page.RoutingSavings.Note = "Routing savings aren't available yet — the endpoint may not be deployed."
		return
	}
	var rs RoutingSavingsView
	if json.Unmarshal(body, &rs) == nil {
		rs.Has = true
		page.RoutingSavings = rs
	}
}

// fillCostsDetailData calls the meter for grouped/granular rows + the totals
// strip — the same computation the old fillBillingData did.
func (s *server) fillCostsDetailData(r *http.Request, sess *session, d *CostsDetail) {
	q := url.Values{}
	q.Set("collective_id", sess.CollectiveID)
	if d.GroupBy != "" {
		q.Set(usagequery.GroupBy, d.GroupBy)
	}
	setUsageFilters(q, d.Filters)

	body, status, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil {
		d.Error = "meter unreachable: " + err.Error()
		return
	}
	if status != http.StatusOK {
		d.Error = fmt.Sprintf("meter returned %d: %s", status, string(body))
		return
	}
	rows := decodeResults(bytes.NewReader(body))
	d.Rows = rows
	for _, row := range rows {
		n := int64FromAny(row["interaction_count"], 0)
		d.TotalCount += n
		if d.GroupBy == "status" {
			if row["status"] == "ok" {
				d.OKCount += n
			} else {
				d.Denied += n
			}
		}
	}
	// When grouped by something other than status we still want the OK/denied
	// split — one cheap second query.
	if d.GroupBy != "status" {
		q2 := url.Values{}
		q2.Set("collective_id", sess.CollectiveID)
		q2.Set(usagequery.GroupBy, "status")
		setUsageFilters(q2, d.Filters)
		if body2, _, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q2.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken}); err == nil {
			for _, row := range decodeResults(bytes.NewReader(body2)) {
				n := int64FromAny(row["interaction_count"], 0)
				if row["status"] == "ok" {
					d.OKCount += n
				} else {
					d.Denied += n
				}
			}
		}
	}
}

// handleCostsData is the htmx target for the admin detailed-usage filter form.
// Non-admins never see the form (it's in an admin-gated section), so this returns
// an empty fragment for a non-admin rather than leaking the explorer.
func (s *server) handleCostsData(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if sess == nil || !sess.IsCollectiveAdmin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	page := CostsPage{basePage: basePage{Title: "Costs", Me: sess, Section: "costs"}}
	// The summary currency feeds the explorer's cost column header if needed.
	s.fillCostsDetail(r, sess, &page)
	s.renderFragment(w, "costs_detail_data", page)
}

// handleCostsDownload proxies the meter's CSV endpoint for the admin explorer.
func (s *server) handleCostsDownload(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if sess == nil || !sess.IsCollectiveAdmin {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	q := url.Values{}
	q.Set("collective_id", sess.CollectiveID)
	q.Set(usagequery.Format, "csv")
	if v := r.URL.Query().Get("group_by"); v != "" {
		q.Set(usagequery.GroupBy, v)
	}
	setUsageFilters(q, costsFilters(r))
	body, _, err := s.meterCall(r.Context(), http.MethodGet, "/v1/usage?"+q.Encode(), nil, svcclient.Identity{Bearer: sess.AccessToken})
	if err != nil {
		http.Error(w, "meter unreachable: "+err.Error(), http.StatusBadGateway)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", "attachment; filename=\"usage.csv\"")
	_, _ = w.Write(body)
}

// handleCostsPolicyUpdate updates the cost-distribution policy. The editor lives
// in Collective admin → Cost policy (editing distribution is a governance action,
// ADR-0073). This forwards the PUT to the registry (which enforces
// billing:configure) and PRG-redirects back to the admin Cost-policy tab with a
// flash code. web holds no RBAC of its own — it reflects the registry's status.
func (s *server) handleCostsPolicyUpdate(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r.Context())
	if err := r.ParseForm(); err != nil {
		http.Error(w, "bad form", http.StatusBadRequest)
		return
	}
	markup, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("markup_multiplier")), 64)
	collectiveMarkup, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("collective_key_markup")), 64)
	partnerMarkup, _ := strconv.ParseFloat(strings.TrimSpace(r.FormValue("partner_key_markup")), 64)
	reqBody, _ := json.Marshal(map[string]any{
		"method":                    strings.TrimSpace(r.FormValue("method")),
		"markup_multiplier":         markup,
		"collective_key_markup":     collectiveMarkup,
		"partner_key_markup":        partnerMarkup,
		"concierge_cost_allocation": strings.TrimSpace(r.FormValue("concierge_cost_allocation")),
		"currency":                  strings.TrimSpace(r.FormValue("currency")),
	})

	_, status, err := s.registryCall(r.Context(), sess, http.MethodPut, "/v1/billing/policy", reqBody)
	switch {
	case err != nil:
		http.Redirect(w, r, "/admin?err=policy_unreachable#cost-policy", http.StatusSeeOther)
	case status == http.StatusOK:
		http.Redirect(w, r, "/admin?ok=policy_saved#cost-policy", http.StatusSeeOther)
	case status == http.StatusForbidden:
		http.Redirect(w, r, "/admin?err=policy_forbidden#cost-policy", http.StatusSeeOther)
	default:
		http.Redirect(w, r, "/admin?err=policy_failed#cost-policy", http.StatusSeeOther)
	}
}
