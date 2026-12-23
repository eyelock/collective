// ADR-0099 §4 guard tests: initiation requires the counterparty be in the
// caller's visibility set; forums (partnerOnly) are a Partner surface.
package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/visibility"
)

func TestReviewOpen_VisibilityGuard(t *testing.T) {
	ar := allowedAccess("tell-me-a-joke")
	owner := ar.Agent.OwnerPartner
	do := func(vis visibility.Checker) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", vCaller, vSlug, nil)
		srv := reviewServer(&fakeReviewStore{}, happyResolver())
		srv.visibility = vis
		req := apitypes.InteractRequest{AgentID: ar.Agent.ID, EngagementLevel: "review", Payload: json.RawMessage(`{"topic":"CSS review","text":"take a look"}`)}
		srv.handleReviewInteraction(r.Context(), rec, "c-uuid", ar, vCaller, req)
		return rec
	}

	t.Run("target outside visibility set → 403", func(t *testing.T) {
		if rec := do(&fakeVisibility{hidden: map[string]bool{vCaller + "|" + owner: true}}); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("visibility resolver error → 500 (fail-closed)", func(t *testing.T) {
		if rec := do(&fakeVisibility{err: errors.New("boom")}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("visible target → 200", func(t *testing.T) {
		if rec := do(&fakeVisibility{}); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestConsultancyPropose_VisibilityGuard(t *testing.T) {
	ar := allowedAccess("tax-advisor")
	full := `{"client_partner":"` + clientCaller + `","topic":"Q3 tax planning","scope":"two sessions","compensation_amount":"500.00"}`
	do := func(vis visibility.Checker) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/interactions", "", provCaller, vSlug, nil)
		srv := consultancyServer(&fakeConsultancyStore{}, happyResolver())
		srv.visibility = vis
		req := apitypes.InteractRequest{AgentID: ar.Agent.ID, EngagementLevel: "consultancy", Payload: json.RawMessage(full)}
		srv.handleConsultancyInteraction(r.Context(), rec, "c-uuid", ar, provCaller, req)
		return rec
	}

	t.Run("client outside visibility set → 403", func(t *testing.T) {
		if rec := do(&fakeVisibility{hidden: map[string]bool{provCaller + "|" + clientCaller: true}}); rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("visibility resolver error → 500 (fail-closed)", func(t *testing.T) {
		if rec := do(&fakeVisibility{err: errors.New("boom")}); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("visible client → 200", func(t *testing.T) {
		if rec := do(&fakeVisibility{}); rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestPartnerOnly(t *testing.T) {
	do := func(vis visibility.Checker, callerID string) (*httptest.ResponseRecorder, bool) {
		srv := &server{logger: discardLogger(), collectives: happyResolver(), visibility: vis}
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/v1/forums", "", callerID, vSlug, nil)
		srv.partnerOnly(next).ServeHTTP(rec, r)
		return rec, called
	}

	t.Run("partner standing → passes through", func(t *testing.T) {
		rec, called := do(&fakeVisibility{}, vCaller)
		if !called || rec.Code != http.StatusOK {
			t.Fatalf("called = %v status = %d, want pass-through", called, rec.Code)
		}
	})
	t.Run("associate standing → 403", func(t *testing.T) {
		rec, called := do(&fakeVisibility{standing: map[string]string{vCaller: "associate"}}, vCaller)
		if called || rec.Code != http.StatusForbidden {
			t.Fatalf("called = %v status = %d, want 403 without pass-through", called, rec.Code)
		}
	})
	t.Run("former standing → 403", func(t *testing.T) {
		rec, called := do(&fakeVisibility{standing: map[string]string{vCaller: "former"}}, vCaller)
		if called || rec.Code != http.StatusForbidden {
			t.Fatalf("called = %v status = %d, want 403 without pass-through", called, rec.Code)
		}
	})
	t.Run("resolver error → 500 (fail-closed)", func(t *testing.T) {
		rec, called := do(&fakeVisibility{err: errors.New("boom")}, vCaller)
		if called || rec.Code != http.StatusInternalServerError {
			t.Fatalf("called = %v status = %d, want 500 without pass-through", called, rec.Code)
		}
	})
	t.Run("missing identity → 403", func(t *testing.T) {
		rec, called := do(&fakeVisibility{}, "")
		if called || rec.Code != http.StatusForbidden {
			t.Fatalf("called = %v status = %d, want 403 without pass-through", called, rec.Code)
		}
	})
}

func TestPartnerOrParticipant(t *testing.T) {
	const discussion = "44444444-4444-4444-4444-444444444444"
	do := func(vis visibility.Checker, fs *fakeForumStore, id string) (*httptest.ResponseRecorder, bool) {
		srv := &server{logger: discardLogger(), collectives: happyResolver(), visibility: vis, forums: fs}
		called := false
		next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { called = true })
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/v1/discussions/"+id, "", vCaller, vSlug, nil)
		r.SetPathValue("id", id)
		srv.partnerOrParticipant(next).ServeHTTP(rec, r)
		return rec, called
	}

	t.Run("partner standing → passes", func(t *testing.T) {
		rec, called := do(&fakeVisibility{}, &fakeForumStore{}, discussion)
		if !called || rec.Code != http.StatusOK {
			t.Fatalf("called = %v status = %d, want pass-through", called, rec.Code)
		}
	})
	t.Run("associate participant → passes", func(t *testing.T) {
		rec, called := do(&fakeVisibility{standing: map[string]string{vCaller: "associate"}},
			&fakeForumStore{participant: true}, discussion)
		if !called || rec.Code != http.StatusOK {
			t.Fatalf("called = %v status = %d, want pass-through", called, rec.Code)
		}
	})
	t.Run("associate non-participant → 404 (silent denial)", func(t *testing.T) {
		rec, called := do(&fakeVisibility{standing: map[string]string{vCaller: "associate"}},
			&fakeForumStore{participant: false}, discussion)
		if called || rec.Code != http.StatusNotFound {
			t.Fatalf("called = %v status = %d, want 404 without pass-through", called, rec.Code)
		}
	})
	t.Run("former standing → 404", func(t *testing.T) {
		rec, called := do(&fakeVisibility{standing: map[string]string{vCaller: "former"}},
			&fakeForumStore{participant: true}, discussion)
		if called || rec.Code != http.StatusNotFound {
			t.Fatalf("called = %v status = %d, want 404 without pass-through", called, rec.Code)
		}
	})
	t.Run("standing resolver error → 500 (fail-closed)", func(t *testing.T) {
		rec, called := do(&fakeVisibility{err: errors.New("boom")}, &fakeForumStore{}, discussion)
		if called || rec.Code != http.StatusInternalServerError {
			t.Fatalf("called = %v status = %d, want 500 without pass-through", called, rec.Code)
		}
	})
}
