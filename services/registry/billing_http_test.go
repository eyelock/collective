package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// fakeBilling is a billingStore double: canned reads, recorded upserts.
type fakeBilling struct {
	policy CostDistributionPolicy
	getErr error

	upsertErr    error
	upsertCalled bool
	got          CostDistributionPolicy
}

func (f *fakeBilling) GetPolicy(_ context.Context, _ string) (CostDistributionPolicy, error) {
	return f.policy, f.getErr
}

func (f *fakeBilling) UpsertPolicy(_ context.Context, p CostDistributionPolicy) (CostDistributionPolicy, error) {
	f.upsertCalled = true
	f.got = p
	if f.upsertErr != nil {
		return CostDistributionPolicy{}, f.upsertErr
	}
	return p, nil
}

const billingCaller = "00000000-0000-0000-0000-000000000001"

// billingServer wires a server with the billing + rbac fakes; collective
// resolves to a fixed id.
func billingServer(rbac *fakeRBAC, billing *fakeBilling) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "0c000000-0000-0000-0000-000000000000"},
		rbac:        rbac,
		billing:     billing,
	}
}

// billingReq builds a request carrying a verified caller + collective slug,
// as the auth middleware would stamp them.
func billingReq(method, target, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	ctx := context.WithValue(r.Context(), ctxKeyPartnerID, billingCaller)
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, "c0")
	return r.WithContext(ctx)
}

func TestHandleGetBillingPolicy(t *testing.T) {
	t.Run("denied without billing:read", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: false}, &fakeBilling{})
		rec := httptest.NewRecorder()
		s.handleGetBillingPolicy(rec, billingReq(http.MethodGet, "/v1/billing/policy", ""))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
	})

	t.Run("returns configured policy", func(t *testing.T) {
		bill := &fakeBilling{policy: CostDistributionPolicy{
			CollectiveID: "c0id", Method: "even", MarkupMultiplier: 1.0, Currency: "GBP",
		}}
		s := billingServer(&fakeRBAC{hasAllowed: true}, bill)
		rec := httptest.NewRecorder()
		s.handleGetBillingPolicy(rec, billingReq(http.MethodGet, "/v1/billing/policy", ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		body := decodeBody(t, rec)
		if body["method"] != "even" || body["currency"] != "GBP" {
			t.Errorf("unexpected body: %v", body)
		}
	})

	t.Run("unset policy returns counts-only default, not 404", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: true}, &fakeBilling{getErr: pgx.ErrNoRows})
		rec := httptest.NewRecorder()
		s.handleGetBillingPolicy(rec, billingReq(http.MethodGet, "/v1/billing/policy", ""))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := decodeBody(t, rec)
		if body["method"] != "usage_proportional" || body["markup_multiplier"].(float64) != 1 ||
			body["collective_key_markup"].(float64) != 0 || body["concierge_cost_allocation"] != "even" {
			t.Errorf("default policy wrong: %v", body)
		}
	})
}

func TestHandlePutBillingPolicy(t *testing.T) {
	t.Run("denied without billing:configure", func(t *testing.T) {
		bill := &fakeBilling{}
		s := billingServer(&fakeRBAC{hasAllowed: false}, bill)
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"even"}`))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
		if bill.upsertCalled {
			t.Error("upsert must not be called when forbidden")
		}
	})

	t.Run("valid configure persists with caller as updated_by", func(t *testing.T) {
		bill := &fakeBilling{}
		s := billingServer(&fakeRBAC{hasAllowed: true}, bill)
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy",
			`{"method":"usage_proportional","markup_multiplier":1.5,"collective_key_markup":0.2,"partner_key_markup":0.1,"concierge_cost_allocation":"per_caller","currency":"USD"}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if !bill.upsertCalled {
			t.Fatal("upsert not called")
		}
		if bill.got.Method != "usage_proportional" || bill.got.MarkupMultiplier != 1.5 ||
			bill.got.CollectiveKeyMarkup != 0.2 || bill.got.PartnerKeyMarkup != 0.1 ||
			bill.got.ConciergeAllocation != "per_caller" || bill.got.Currency != "USD" {
			t.Errorf("upsert args wrong: %+v", bill.got)
		}
		if bill.got.UpdatedBy != billingCaller {
			t.Errorf("updated_by = %q, want caller %q", bill.got.UpdatedBy, billingCaller)
		}
	})

	t.Run("empty currency defaults to USD", func(t *testing.T) {
		bill := &fakeBilling{}
		s := billingServer(&fakeRBAC{hasAllowed: true}, bill)
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"even"}`))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		if bill.got.Currency != "USD" {
			t.Errorf("currency = %q, want USD", bill.got.Currency)
		}
		if bill.got.MarkupMultiplier != 1.0 {
			t.Errorf("omitted markup should default to 1.0, got %v", bill.got.MarkupMultiplier)
		}
	})

	t.Run("unknown method is 400, no upsert", func(t *testing.T) {
		bill := &fakeBilling{}
		s := billingServer(&fakeRBAC{hasAllowed: true}, bill)
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"barter"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
		if bill.upsertCalled {
			t.Error("upsert must not be called for invalid method")
		}
	})

	t.Run("negative markup is 400", func(t *testing.T) {
		bill := &fakeBilling{}
		s := billingServer(&fakeRBAC{hasAllowed: true}, bill)
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"even","markup_multiplier":-1}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
		if bill.upsertCalled {
			t.Error("upsert must not be called for negative markup")
		}
	})

	t.Run("invalid concierge allocation is 400", func(t *testing.T) {
		bill := &fakeBilling{}
		s := billingServer(&fakeRBAC{hasAllowed: true}, bill)
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"even","concierge_cost_allocation":"random"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
		if bill.upsertCalled {
			t.Error("upsert must not be called for invalid concierge allocation")
		}
	})

	t.Run("malformed JSON is 400", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: true}, &fakeBilling{})
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{not json`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})
}
