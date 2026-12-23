package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

type fakeCostStore struct {
	rows   []vendorModelCost
	err    error
	called bool
	since  time.Time
}

func (f *fakeCostStore) CostByVendorModel(_ context.Context, _ string, since time.Time) ([]vendorModelCost, error) {
	f.called = true
	f.since = since
	return f.rows, f.err
}

func newCostAPIForTest(caller svcclient.Caller, store costStore, res collectiveResolver) costAPI {
	return newCostAPI(store, caller, res, discardLogger())
}

func TestCostHandle(t *testing.T) {
	okResolver := fakeResolver{id: "0c000000-0000-0000-0000-000000000000"}

	t.Run("denied without billing:read -> 403, store untouched", func(t *testing.T) {
		store := &fakeCostStore{}
		a := newCostAPIForTest(fakeCaller{allowed: false}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
		if store.called {
			t.Error("store must not be queried when forbidden")
		}
	})

	t.Run("registry error -> 502 (fail closed)", func(t *testing.T) {
		a := newCostAPIForTest(fakeCaller{err: errors.New("registry down")}, &fakeCostStore{}, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d, want 502", rec.Code)
		}
	})

	t.Run("collective resolve error -> 400", func(t *testing.T) {
		a := newCostAPIForTest(fakeCaller{allowed: true}, &fakeCostStore{}, fakeResolver{err: errors.New("unknown slug")})
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("cost query error -> 500", func(t *testing.T) {
		a := newCostAPIForTest(fakeCaller{allowed: true}, &fakeCostStore{err: errors.New("db")}, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("allowed -> 200 with rolled-up totals, store queried", func(t *testing.T) {
		store := &fakeCostStore{rows: []vendorModelCost{
			{Vendor: "anthropic", Model: "claude-sonnet-4-6", Calls: 2, Cost: 0.0222, Currency: "USD"},
			{Vendor: "openai", Model: "gpt-x", Calls: 1, Cost: 0, Currency: "USD", UnpricedCalls: 1},
		}}
		a := newCostAPIForTest(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if !store.called {
			t.Error("store should be queried when allowed")
		}
		var got costResult
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("bad JSON: %v", err)
		}
		if got.TotalCalls != 3 || !approx(got.TotalCost, 0.0222) {
			t.Errorf("totals wrong: %+v", got)
		}
		if len(got.ByVendorModel) != 2 {
			t.Errorf("expected 2 vendor/model rows, got %d", len(got.ByVendorModel))
		}
	})
}
