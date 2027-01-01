package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/usagequery"
)

// Shared cost fixtures (formerly in handlers_billing_admin_test.go, which was
// retired with the old /billing surfaces). distJSON has two Partners — kai and
// sam — so the privacy test can assert a non-admin never sees the OTHER one.
const (
	policyJSON = `{"collective_id":"c0","method":"usage_proportional","markup_multiplier":1.0,"collective_key_markup":0.0,"partner_key_markup":0.0,"concierge_cost_allocation":"even","currency":"USD","updated_by":"00000000-0000-0000-0000-000000000001"}`
	distJSON   = `{"method":"usage_proportional","markup_multiplier":1.0,"collective_key_markup":0.0,"partner_key_markup":0.0,"concierge_cost_allocation":"even","currency":"USD","total_interactions":5,"total_cost":0.05,"total_true_cost":0.05,"partners":[{"partner_id":"p1","username":"kai","interactions":3,"cost":0.03,"true_cost":0.03},{"partner_id":"p2","username":"sam","interactions":2,"cost":0.02,"true_cost":0.02}]}`
	// A distribution whose own row matches the test caller (tPartner), so the
	// "your costs" card reads from the authoritative split.
	distMineJSON = `{"method":"usage_proportional","markup_multiplier":1.0,"collective_key_markup":0.0,"partner_key_markup":0.0,"concierge_cost_allocation":"even","currency":"USD","total_interactions":7,"total_cost":0.07,"total_true_cost":0.07,"partners":[{"partner_id":"` + tPartner + `","username":"alice","interactions":4,"cost":0.04,"true_cost":0.04},{"partner_id":"p2","username":"sam","interactions":3,"cost":0.03,"true_cost":0.03}]}`
	// ADR-0159 §6 — one routed skill with a real projected-saving figure.
	routingSavingsJSON = `{"currency":"USD","total_served_cost":0.01,"total_projected_saving":0.09,"by_skill":[{"skill_id":"s1","skill_name":"property-law","workspace_slug":"kai","calls":5,"served_vendor":"anthropic","served_model":"claude-haiku-4-5","served_cost":0.01,"counterfactual_vendor":"anthropic","counterfactual_model":"claude-opus-4-8","estimator":"skill_historical_mean","projected_saving":0.09,"routing_eval_id":"eval-1","unpriced_rows":0}]}`
)

// adminCtxReq is ctxReq with the session flagged a Collective Admin — the gate
// the /costs admin sections key off (.Me.IsCollectiveAdmin, probed at login).
func adminCtxReq(method, target, body string, paths map[string]string) *http.Request {
	r := ctxReq(method, target, body, paths)
	sess := sessionFrom(r.Context())
	sess.IsCollectiveAdmin = true
	return r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, sess))
}

func TestHandleCosts_sharedSummaryAndYourCost_everyone(t *testing.T) {
	// A plain (non-admin) Partner. distMineJSON carries the caller's own row.
	meter := newFake().on(http.MethodGet, "/v1/usage/distribution", http.StatusOK, distMineJSON)
	s := newTestServer(t, nil, nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, ctxReq(http.MethodGet, "/costs", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()

	// Shared summary (everyone): collective total + method + currency (the
	// "Collective" tab; "Collective summary" was a heading before the tab redesign).
	for _, want := range []string{`aria-controls="collective"`, "Total interactions", "0.07", "usage_proportional", "USD", "Distribution method"} {
		if !strings.Contains(body, want) {
			t.Errorf("shared summary missing %q", want)
		}
	}
	// Your costs (everyone): own interaction count + billed/true cost from the row.
	for _, want := range []string{"Your costs", "Your interactions", "Your billed cost", "Your true cost", "0.04"} {
		if !strings.Contains(body, want) {
			t.Errorf("your-cost card missing %q", want)
		}
	}
}

// THE privacy assertion: a non-admin render of /costs must NOT contain another
// Partner's name+cost row — only their own + the totals. The admin-only
// per-Partner breakdown table must be absent entirely.
func TestHandleCosts_nonAdminPrivacy(t *testing.T) {
	// distJSON has kai (p1) and sam (p2); the caller (tPartner) is neither, so
	// no own row — but crucially neither other Partner may leak.
	meter := newFake().on(http.MethodGet, "/v1/usage/distribution", http.StatusOK, distJSON)
	s := newTestServer(t, nil, nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, ctxReq(http.MethodGet, "/costs", "", nil))
	body := rec.Body.String()

	if strings.Contains(body, "Per-Partner breakdown") {
		t.Error("non-admin must NOT see the per-Partner breakdown table")
	}
	// No other Partner's name from the distribution split.
	for _, leak := range []string{"kai", "sam"} {
		if strings.Contains(body, leak) {
			t.Errorf("non-admin render leaked another Partner's name %q", leak)
		}
	}
	// No per-Partner cost figures (0.03 / 0.02) either.
	for _, leak := range []string{"0.03", "0.02"} {
		if strings.Contains(body, leak) {
			t.Errorf("non-admin render leaked another Partner's cost %q", leak)
		}
	}
	// No policy editor / detailed usage explorer for a non-admin.
	for _, leak := range []string{"Save policy", "Admin · detailed usage", "/costs/policy"} {
		if strings.Contains(body, leak) {
			t.Errorf("non-admin saw admin-only element %q", leak)
		}
	}
	// The totals are still shared (transparency) — the Collective tab + its figures.
	if !strings.Contains(body, "Total interactions") || !strings.Contains(body, `aria-controls="collective"`) {
		t.Error("non-admin should still see the shared collective summary (totals)")
	}
}

// Admin /costs shows the per-Partner breakdown, the cost-distribution policy
// READ-ONLY (values from the live distribution), and the detailed usage explorer.
// The policy EDITOR moved to Collective admin → Cost policy (ADR-0073), so /costs
// no longer fetches or renders an editable form.
func TestHandleCosts_adminSeesBreakdownReadOnlyPolicyAndUsage(t *testing.T) {
	// /v1/usage (detailed explorer + your-cost fallback) and /v1/members,
	// /v1/agents (option lists) fall through to the {} default harmlessly.
	reg := newFake()
	meter := newFake().on(http.MethodGet, "/v1/usage/distribution", http.StatusOK, distJSON)
	s := newTestServer(t, reg, nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, adminCtxReq(http.MethodGet, "/costs", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()

	for _, want := range []string{
		"Per-Partner breakdown", "kai", "sam", // breakdown by name
		"usage_proportional",          // policy method, read-only from the distribution
		"Cost policy",                 // points to where editing lives (admin)
		"/costs/data", "Download CSV", // detailed explorer
	} {
		if !strings.Contains(body, want) {
			t.Errorf("admin /costs missing %q", want)
		}
	}
	// The editor itself is NOT on /costs — no Save form, no policy fetch.
	for _, gone := range []string{"Save policy", `action="/costs/policy"`, `action="/admin/cost-policy"`} {
		if strings.Contains(body, gone) {
			t.Errorf("/costs must not host the policy editor; found %q", gone)
		}
	}
	if c := reg.lastTo(http.MethodGet, "/v1/billing/policy"); c != nil {
		t.Errorf("/costs should no longer fetch the policy, but it did: %+v", c)
	}
}

// Cost that names no member has no Partner row, so the breakdown shows it on its
// own line, and a split with nothing else does not read as "no usage".
func TestHandleCosts_adminSeesUnattributedCost(t *testing.T) {
	only := `{"method":"usage_proportional","currency":"USD","total_cost":2,"total_true_cost":2.5,"unattributed_cost":2,"unattributed_true_cost":2.5,"partners":[]}`
	for body, want := range map[string]bool{only: true, distJSON: false} {
		meter := newFake().on(http.MethodGet, "/v1/usage/distribution", http.StatusOK, body)
		s := newTestServer(t, newFake(), nil, meter)
		rec := httptest.NewRecorder()
		s.handleCosts(rec, adminCtxReq(http.MethodGet, "/costs", "", nil))
		page := rec.Body.String()
		if got := strings.Contains(page, "Unattributed (no member recorded)"); got != want {
			t.Errorf("unattributed row shown = %v, want %v", got, want)
		}
		if want && (!strings.Contains(page, "2.5000") || strings.Contains(page, "No usage recorded yet.</td>")) {
			t.Errorf("breakdown should carry the unattributed cost and not claim there is no usage")
		}
	}
}

// ADR-0159 §6's regression guard: the admin Costs tab must label every routed
// skill's saving figure "projected saving" VERBATIM — never a bare "saving" —
// so the honesty requirement can't silently regress under future edits.
func TestHandleCosts_adminRoutingSavingsLabelledProjection(t *testing.T) {
	reg := newFake()
	meter := newFake().
		on(http.MethodGet, "/v1/distribution", http.StatusOK, distJSON).
		on(http.MethodGet, "/v1/usage/routing-savings", http.StatusOK, routingSavingsJSON)
	s := newTestServer(t, reg, nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, adminCtxReq(http.MethodGet, "/costs", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()

	if !strings.Contains(body, "projected saving") {
		t.Error(`admin /costs must label the routing saving "projected saving" verbatim`)
	}
	for _, want := range []string{"property-law", "claude-haiku-4-5", "claude-opus-4-8", "0.0900", "0.0100"} {
		if !strings.Contains(body, want) {
			t.Errorf("admin /costs routing section missing %q", want)
		}
	}
	// Never a bare "saving" divorced from the word "projected" right next to it.
	if strings.Contains(body, "Saving</") || strings.Contains(body, ">Saving<") {
		t.Error("admin /costs must never show a bare, unlabelled saving figure")
	}
}

// A non-admin must never see the routing-savings section at all (same
// billing:read gate as True LLM cost).
func TestHandleCosts_nonAdminNeverSeesRoutingSavings(t *testing.T) {
	meter := newFake().
		on(http.MethodGet, "/v1/distribution", http.StatusOK, distMineJSON).
		on(http.MethodGet, "/v1/usage/routing-savings", http.StatusOK, routingSavingsJSON)
	s := newTestServer(t, nil, nil, meter)
	rec := httptest.NewRecorder()
	s.handleCosts(rec, ctxReq(http.MethodGet, "/costs", "", nil))
	body := rec.Body.String()

	if strings.Contains(body, "projected saving") || strings.Contains(body, "property-law") {
		t.Error("non-admin must not see the routing-savings section")
	}
	if meter.lastTo(http.MethodGet, "/v1/usage/routing-savings") != nil {
		t.Error("non-admin render must not even query the routing-savings endpoint")
	}
}

// The policy update handler (now POST /admin/cost-policy) PRG-redirects to the
// admin Cost-policy tab with a flash code reflecting the registry's status.
func TestHandleCostsPolicyUpdate(t *testing.T) {
	t.Run("valid update → 303 to admin cost-policy, PUT body forwarded", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/billing/policy", http.StatusOK, policyJSON)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		form := "method=even&markup_multiplier=1.5&collective_key_markup=0.2&partner_key_markup=0.1&concierge_cost_allocation=per_caller&currency=GBP"
		s.handleCostsPolicyUpdate(rec, adminCtxReq(http.MethodPost, "/admin/cost-policy", form, nil))
		if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/admin?ok=policy_saved") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
		c := reg.lastTo(http.MethodPut, "/v1/billing/policy")
		if c == nil || !strings.Contains(string(c.body), `"method":"even"`) || !strings.Contains(string(c.body), `"currency":"GBP"`) ||
			!strings.Contains(string(c.body), `"markup_multiplier":1.5`) || !strings.Contains(string(c.body), `"concierge_cost_allocation":"per_caller"`) {
			t.Errorf("PUT body wrong: %s", string(c.body))
		}
	})

	t.Run("registry 403 → 303 with policy_forbidden flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/billing/policy", http.StatusForbidden, `{"reason":"denied"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleCostsPolicyUpdate(rec, adminCtxReq(http.MethodPost, "/admin/cost-policy", "method=even", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=policy_forbidden") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})

	t.Run("registry 400 → 303 with policy_failed flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/billing/policy", http.StatusBadRequest, `{"reason":"bad method"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleCostsPolicyUpdate(rec, adminCtxReq(http.MethodPost, "/admin/cost-policy", "method=barter", nil))
		if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "err=policy_failed") {
			t.Fatalf("code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
		}
	})
}

// The retired /billing and /billing/policy URLs redirect to /costs.
func TestHandleBillingRedirect(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	for _, from := range []string{"/billing", "/billing/policy"} {
		rec := httptest.NewRecorder()
		s.handleBillingRedirect(rec, ctxReq(http.MethodGet, from, "", nil))
		if rec.Code != http.StatusMovedPermanently {
			t.Errorf("%s → code %d, want 301", from, rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc != "/costs" {
			t.Errorf("%s → Location %q, want /costs", from, loc)
		}
	}
}

// The htmx data fragment + CSV download are admin-only — a non-admin gets 403.
func TestHandleCostsData_adminOnly(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)

	rec := httptest.NewRecorder()
	s.handleCostsData(rec, ctxReq(http.MethodGet, "/costs/data", "", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin /costs/data = %d, want 403", rec.Code)
	}

	rec = httptest.NewRecorder()
	s.handleCostsDownload(rec, ctxReq(http.MethodGet, "/costs/download", "", nil))
	if rec.Code != http.StatusForbidden {
		t.Errorf("non-admin /costs/download = %d, want 403", rec.Code)
	}
}

// The explorer's Caller filter must reach the meter under the name the meter
// reads (usagequery.Partner), for the table, the totals and the CSV.
func TestCostsExplorer_callerFiltersTheMeterReads(t *testing.T) {
	const filters = "?caller=p1&agent=a1&since=2026-01-01&to=2026-01-31"
	want := map[string]string{
		usagequery.Partner: "p1",
		usagequery.Agent:   "a1",
		usagequery.Since:   "2026-01-01",
		usagequery.To:      "2026-01-31",
	}
	cases := []struct {
		name, target string
		handler      func(*server) http.HandlerFunc
		calls        int
	}{
		{"table and totals", "/costs/data" + filters, func(s *server) http.HandlerFunc { return s.handleCostsData }, 2},
		{"csv", "/costs/download" + filters, func(s *server) http.HandlerFunc { return s.handleCostsDownload }, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			meter := newFake()
			s := newTestServer(t, nil, nil, meter)
			c.handler(s)(httptest.NewRecorder(), adminCtxReq(http.MethodGet, c.target, "", nil))

			calls := 0
			for _, req := range meter.seen {
				u, err := url.Parse(req.path)
				if err != nil {
					t.Fatal(err)
				}
				if u.Path != "/v1/usage" {
					continue
				}
				calls++
				for k, v := range want {
					if got := u.Query().Get(k); got != v {
						t.Errorf("%s: %s = %q, want %q", req.path, k, got, v)
					}
				}
			}
			if calls != c.calls {
				t.Errorf("meter /v1/usage calls = %d, want %d", calls, c.calls)
			}
		})
	}
}

// The htmx swap replaces only the data fragment, so the CSV link must be in it
// to carry the filters now selected.
func TestCostsExplorer_downloadLinkFollowsFilters(t *testing.T) {
	s := newTestServer(t, nil, nil, newFake())
	rec := httptest.NewRecorder()
	s.handleCostsData(rec, adminCtxReq(http.MethodGet, "/costs/data?caller=p1&group_by=day", "", nil))
	body := rec.Body.String()
	for _, want := range []string{`id="download-link"`, "group_by=day", "caller=p1"} {
		if !strings.Contains(body, want) {
			t.Errorf("fragment missing %q:\n%s", want, body)
		}
	}
}
