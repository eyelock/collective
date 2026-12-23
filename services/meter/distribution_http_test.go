package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/svcclient"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// --- fakes for the distribution seams ---------------------------------------

type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) resolve(context.Context, string) (string, error) { return f.id, f.err }

type fakeDistStore struct {
	policy      distributionPolicy
	policyErr   error
	costRows    []partnerCostRow
	costErr     error
	usageRows   []partnerCost
	usageErr    error
	unpriced    int64
	unpricedErr error

	usageCalledWith string // records the method passed to PartnerUsage
	costCalledWith  string // records the method passed to PartnerCost
}

func (f *fakeDistStore) GetPolicy(context.Context, string) (distributionPolicy, error) {
	return f.policy, f.policyErr
}
func (f *fakeDistStore) PartnerUsage(_ context.Context, _, method string) ([]partnerCost, error) {
	f.usageCalledWith = method
	return f.usageRows, f.usageErr
}
func (f *fakeDistStore) PartnerCost(_ context.Context, _, method string, _ time.Time) ([]partnerCostRow, error) {
	f.costCalledWith = method
	return f.costRows, f.costErr
}
func (f *fakeDistStore) UnpricedCalls(_ context.Context, _ string, _ time.Time) (int64, error) {
	return f.unpriced, f.unpricedErr
}

// fakeCaller is an svcclient.Caller returning a canned permission-check answer.
type fakeCaller struct {
	allowed bool
	err     error
}

func (f fakeCaller) Call(context.Context, string, string, []byte, svcclient.Identity) ([]byte, int, error) {
	return nil, 0, f.err
}
func (f fakeCaller) CallWithContentType(context.Context, string, string, []byte, string, svcclient.Identity) ([]byte, int, error) {
	return nil, 0, f.err
}
func (f fakeCaller) CallResp(context.Context, string, string, []byte, svcclient.Identity) (svcclient.Response, error) {
	return svcclient.Response{}, f.err
}
func (f fakeCaller) GetJSON(context.Context, string, svcclient.Identity) (map[string]any, error) {
	if f.err != nil {
		return nil, f.err
	}
	return map[string]any{"allowed": f.allowed}, nil
}
func (f fakeCaller) Stream(context.Context, string, svcclient.Identity) (*http.Response, error) {
	return nil, f.err
}

func distAPIReq() *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/v1/usage/distribution", nil)
	r.Header.Set("Authorization", "Bearer tok")
	ctx := context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0")
	ctx = context.WithValue(ctx, ctxKeyPartnerID, "00000000-0000-0000-0000-000000000001")
	return r.WithContext(ctx)
}

func newDistAPI(caller svcclient.Caller, store distributionStore, res collectiveResolver) distributionAPI {
	return newDistributionAPI(store, caller, res, discardLogger())
}

// passThroughPolicy is the common usage_proportional + markup 1.0 policy used by
// the positive handler tests.
func passThroughPolicy(method string) distributionPolicy {
	return distributionPolicy{Method: method, MarkupMultiplier: 1.0, ConciergeAllocation: "even", Currency: "USD"}
}

func TestMeterContextHelpers(t *testing.T) {
	ctx := context.WithValue(context.Background(), ctxKeyPartnerID, "p1")
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, "c0")
	if got := callerFromContext(ctx); got != "p1" {
		t.Errorf("callerFromContext = %q, want p1", got)
	}
	if got := collectiveSlugFromContext(ctx); got != "c0" {
		t.Errorf("collectiveSlugFromContext = %q, want c0", got)
	}
	if got := callerFromContext(context.Background()); got != "" {
		t.Errorf("empty context should yield empty caller, got %q", got)
	}
}

func TestDistributionHandle(t *testing.T) {
	okResolver := fakeResolver{id: "0c000000-0000-0000-0000-000000000000"}

	t.Run("denied without billing:read -> 403, store untouched", func(t *testing.T) {
		store := &fakeDistStore{}
		a := newDistAPI(fakeCaller{allowed: false}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
		if store.usageCalledWith != "" || store.costCalledWith != "" {
			t.Error("store must not be queried when forbidden")
		}
	})

	t.Run("registry error -> 502 (fail closed)", func(t *testing.T) {
		a := newDistAPI(fakeCaller{err: errors.New("registry down")}, &fakeDistStore{}, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d, want 502", rec.Code)
		}
	})

	t.Run("collective resolve error -> 400", func(t *testing.T) {
		a := newDistAPI(fakeCaller{allowed: true}, &fakeDistStore{}, fakeResolver{err: errors.New("unknown slug")})
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("policy read error -> 500", func(t *testing.T) {
		store := &fakeDistStore{policyErr: errors.New("db")}
		a := newDistAPI(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("cost query error -> 500", func(t *testing.T) {
		store := &fakeDistStore{policy: passThroughPolicy("usage_proportional"), costErr: errors.New("db")}
		a := newDistAPI(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("usage query error -> 500", func(t *testing.T) {
		store := &fakeDistStore{policy: passThroughPolicy("usage_proportional"), usageErr: errors.New("db")}
		a := newDistAPI(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("allowed -> 200 with the computed split, policy method passed to store", func(t *testing.T) {
		store := &fakeDistStore{
			policy: passThroughPolicy("usage_proportional"),
			costRows: []partnerCostRow{
				{PartnerID: "p1", Username: "kai", AgentPlatform: 0.03},
				{PartnerID: "p2", Username: "sam", AgentPlatform: 0.02},
			},
			usageRows: []partnerCost{
				{PartnerID: "p1", Username: "kai", Interactions: 3},
				{PartnerID: "p2", Username: "sam", Interactions: 2},
			},
		}
		a := newDistAPI(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200 (%s)", rec.Code, rec.Body.String())
		}
		if store.costCalledWith != "usage_proportional" || store.usageCalledWith != "usage_proportional" {
			t.Errorf("methods = cost %q usage %q, want usage_proportional", store.costCalledWith, store.usageCalledWith)
		}
		var got distributionResult
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("bad JSON: %v", err)
		}
		if got.TotalInteractions != 5 || got.Method != "usage_proportional" {
			t.Errorf("unexpected result: %+v", got)
		}
		if !approx(got.TotalCost, 0.05) || !approx(got.TotalTrueCost, 0.05) {
			t.Errorf("totals wrong: billed %v true %v", got.TotalCost, got.TotalTrueCost)
		}
		if len(got.Partners) != 2 || !approx(got.Partners[0].Cost, 0.03) {
			t.Errorf("split not computed: %+v", got.Partners)
		}
	})

	t.Run("even method flows through to the store + compute", func(t *testing.T) {
		store := &fakeDistStore{
			policy: passThroughPolicy("even"),
			costRows: []partnerCostRow{
				{PartnerID: "p1", AgentPlatform: 0.03},
				{PartnerID: "p2", AgentPlatform: 0.02},
			},
		}
		a := newDistAPI(fakeCaller{allowed: true}, store, okResolver)
		rec := httptest.NewRecorder()
		a.handle(rec, distAPIReq())
		if store.costCalledWith != "even" {
			t.Errorf("method = %q, want even", store.costCalledWith)
		}
		var got distributionResult
		_ = json.Unmarshal(rec.Body.Bytes(), &got)
		if !approx(got.Partners[0].Cost, got.Partners[1].Cost) {
			t.Errorf("even split should be equal: %+v", got.Partners)
		}
	})
}
