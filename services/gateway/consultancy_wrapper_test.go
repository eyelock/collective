// consultancy_wrapper_test.go — unit coverage for consultancy_wrapper.go's
// composition-root glue: consultancyDeps() wiring and the thin forwarding
// handler methods not already exercised via transitions_test.go's
// cross-domain graduation/freeze-gate scenarios (handleAcceptConsultancy,
// handleDeclineConsultancy, handleConsultancyInteraction).
package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/consultancy"
)

func TestConsultancyDeps_Wiring(t *testing.T) {
	cs := &fakeConsultancyStore{}
	srv := consultancyServer(cs, happyResolver())
	deps := srv.consultancyDeps()

	if deps.Store != cs {
		t.Error("Deps.Store must be the server's consultancy store")
	}
	if deps.Collectives == nil {
		t.Error("Deps.Collectives must be wired")
	}
	if deps.Visibility == nil {
		t.Error("Deps.Visibility must be wired")
	}
	if deps.Logger == nil {
		t.Error("Deps.Logger must be wired")
	}
	if _, ok := deps.Supersession.(consultancySupersessionAdapter); !ok {
		t.Errorf("Deps.Supersession = %T, want consultancySupersessionAdapter", deps.Supersession)
	}
}

func TestHandleResolveConsultancy_Forwards(t *testing.T) {
	cs := &fakeConsultancyStore{
		loadActProvider: provCaller, loadActClient: clientCaller, loadActAgent: vUUID,
		loadActName: "tax-advisor", loadActStatus: "accepted",
		setAffected: 1,
	}
	srv := consultancyServer(cs, happyResolver())
	srv.transitions = &fakeTransitionsStore{}

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/consultancies/"+vUUID+"/resolve", "", provCaller, vSlug, map[string]string{"id": vUUID})
	srv.handleResolveConsultancy(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if cs.setTo != "resolved" {
		t.Errorf("setTo = %q, want resolved (handler must forward to consultancyDeps().HandleResolveConsultancy)", cs.setTo)
	}
}

func TestHandleListConsultancy_Forwards(t *testing.T) {
	cs := &fakeConsultancyStore{list: []consultancy.ConsultancySummary{{ID: "e1"}}}
	srv := consultancyServer(cs, happyResolver())

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/consultancies", "", provCaller, vSlug, nil)
	srv.handleListConsultancy(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleGetConsultancy_Forwards(t *testing.T) {
	cs := &fakeConsultancyStore{get: consultancy.ConsultancySummary{ID: vUUID, ProviderPartner: provCaller, ClientPartner: clientCaller}}
	srv := consultancyServer(cs, happyResolver())

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/consultancies/"+vUUID, "", provCaller, vSlug, map[string]string{"id": vUUID})
	srv.handleGetConsultancy(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
}
