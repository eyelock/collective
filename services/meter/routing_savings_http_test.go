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

type fakeRoutingSavingsStore struct {
	rows   []routingSavingRow
	err    error
	called bool
	since  time.Time
}

func (f *fakeRoutingSavingsStore) RoutingSavingsBySkill(_ context.Context, _ string, since time.Time) ([]routingSavingRow, error) {
	f.called = true
	f.since = since
	return f.rows, f.err
}

func newRoutingSavingsAPIForTest(caller svcclient.Caller, store routingSavingsStore, res collectiveResolver) routingSavingsAPI {
	return newRoutingSavingsAPI(store, caller, res, discardLogger())
}

func TestRoutingSavingsHandle(t *testing.T) {
	okResolver := fakeResolver{id: "0c000000-0000-0000-0000-000000000000"}

	t.Run("denied without billing:read -> 403, store untouched", func(t *testing.T) {
		store := &fakeRoutingSavingsStore{}
		a := newRoutingSavingsAPIForTest(fakeCaller{allowed: false}, store, okResolver)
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
		a := newRoutingSavingsAPIForTest(fakeCaller{err: errors.New("registry down")}, &fakeRoutingSavingsStore{}, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d, want 502", rec.Code)
		}
	})

	t.Run("collective resolve error -> 400", func(t *testing.T) {
		a := newRoutingSavingsAPIForTest(fakeCaller{allowed: true}, &fakeRoutingSavingsStore{}, fakeResolver{err: errors.New("unknown slug")})
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("query error -> 500", func(t *testing.T) {
		a := newRoutingSavingsAPIForTest(fakeCaller{allowed: true}, &fakeRoutingSavingsStore{err: errors.New("db")}, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("allowed -> 200 with rolled-up totals, store queried", func(t *testing.T) {
		store := &fakeRoutingSavingsStore{rows: []routingSavingRow{
			{SkillID: "s1", SkillName: "property-law", Calls: 5, ServedVendor: "anthropic", ServedModel: "claude-haiku-4-5", ServedCost: 0.01, CounterfactualVendor: "anthropic", CounterfactualModel: "claude-opus-4-8", Estimator: "skill_historical_mean", ProjectedSaving: 0.09, Currency: "USD", RoutingEvalID: "eval-1"},
			{SkillID: "s2", SkillName: "tax-advice", Calls: 2, ServedVendor: "anthropic", ServedModel: "claude-haiku-4-5", ServedCost: 0.004, CounterfactualVendor: "anthropic", CounterfactualModel: "claude-sonnet-4-6", Estimator: "served_output_proxy", ProjectedSaving: 0.02, Currency: "USD", RoutingEvalID: "eval-2"},
		}}
		a := newRoutingSavingsAPIForTest(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if !store.called {
			t.Error("store should be queried when allowed")
		}
		var got routingSavingsResult
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("bad JSON: %v", err)
		}
		if !approx(got.TotalServedCost, 0.014) || !approx(got.TotalProjectedSaving, 0.11) {
			t.Errorf("totals wrong: %+v", got)
		}
		if len(got.BySkill) != 2 {
			t.Errorf("expected 2 per-skill rows, got %d", len(got.BySkill))
		}
	})
}

// --- summariseRoutingSavings (pure) ------------------------------------------

func TestSummariseRoutingSavings_SumsAndFlagsMixedCurrency(t *testing.T) {
	rows := []routingSavingRow{
		{ServedCost: 1, ProjectedSaving: 5, Currency: "USD"},
		{ServedCost: 2, ProjectedSaving: 3, Currency: "USD"},
	}
	got := summariseRoutingSavings(rows)
	if !approx(got.TotalServedCost, 3) || !approx(got.TotalProjectedSaving, 8) || got.Currency != "USD" {
		t.Errorf("got %+v, want served=3 saving=8 currency=USD", got)
	}

	mixed := summariseRoutingSavings([]routingSavingRow{
		{ServedCost: 1, Currency: "USD"},
		{ServedCost: 1, Currency: "EUR"},
	})
	if mixed.Currency != "MIXED" {
		t.Errorf("currency = %q, want MIXED — never blend a summed figure across currencies under one label", mixed.Currency)
	}
}

func TestSummariseRoutingSavings_EmptyRowsIsZeroNotError(t *testing.T) {
	got := summariseRoutingSavings(nil)
	if got.TotalServedCost != 0 || got.TotalProjectedSaving != 0 || len(got.BySkill) != 0 {
		t.Errorf("got %+v, want all-zero for no routed skills", got)
	}
}
