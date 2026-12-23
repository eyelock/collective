package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Error/guard-branch coverage for the billing handlers: collective-resolve
// failure, missing caller, and store errors — the paths the happy-path tests
// in billing_http_test.go don't reach.

// billingReqNoCaller stamps a collective slug but no partner id, so
// requireCaller fails.
func billingReqNoCaller(method, target, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, target, nil)
	} else {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	return r.WithContext(context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0"))
}

// billingServerBadCollective builds a server whose collective resolver errors.
func billingServerBadCollective() *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{err: errors.New("unknown collective")},
		rbac:        &fakeRBAC{hasAllowed: true},
		billing:     &fakeBilling{},
	}
}

func TestBillingPolicyGuardAndErrorPaths(t *testing.T) {
	t.Run("GET unknown collective -> 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		billingServerBadCollective().handleGetBillingPolicy(rec, billingReq(http.MethodGet, "/v1/billing/policy", ""))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("GET without a caller in context -> 401", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: true}, &fakeBilling{})
		rec := httptest.NewRecorder()
		s.handleGetBillingPolicy(rec, billingReqNoCaller(http.MethodGet, "/v1/billing/policy", ""))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code = %d, want 401", rec.Code)
		}
	})

	t.Run("GET store error (not ErrNoRows) -> 500", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: true}, &fakeBilling{getErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handleGetBillingPolicy(rec, billingReq(http.MethodGet, "/v1/billing/policy", ""))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("PUT unknown collective -> 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		billingServerBadCollective().handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"even"}`))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("PUT without a caller in context -> 401", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: true}, &fakeBilling{})
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReqNoCaller(http.MethodPut, "/v1/billing/policy", `{"method":"even"}`))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code = %d, want 401", rec.Code)
		}
	})

	t.Run("PUT store error -> 500", func(t *testing.T) {
		s := billingServer(&fakeRBAC{hasAllowed: true}, &fakeBilling{upsertErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handlePutBillingPolicy(rec, billingReq(http.MethodPut, "/v1/billing/policy", `{"method":"even"}`))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
}
