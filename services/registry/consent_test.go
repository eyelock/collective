package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// fakeConsentStore implements consentStore with canned responses.
type fakeConsentStore struct {
	status    consentStatus
	getErr    error
	upsertErr error
}

func (f *fakeConsentStore) GetConsent(_ context.Context, _, _ string) (consentStatus, error) {
	return f.status, f.getErr
}
func (f *fakeConsentStore) UpsertPreference(_ context.Context, _, _, _ string, _ bool) error {
	return f.upsertErr
}

// consentServer wires the minimum stores needed for the consent handlers.
// /v1/me/consent is caller-scoped by construction — no username to resolve,
// no self check to satisfy.
func consentServer(consent *fakeConsentStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		consent:     consent,
	}
}

func consentReq(method, body string) *http.Request {
	var r *http.Request
	if body == "" {
		r = httptest.NewRequest(method, "/v1/me/consent?collective_id=c0", nil)
	} else {
		r = httptest.NewRequest(method, "/v1/me/consent?collective_id=c0", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
	}
	r = r.WithContext(withCaller(r.Context(), vCaller, "c0"))
	return r
}

// withCaller stamps caller + collective slug into context as the auth
// middleware would (mirrors the helpers in workspaces_test.go).
func withCaller(ctx context.Context, callerID, slug string) context.Context {
	ctx = context.WithValue(ctx, ctxKeyPartnerID, callerID)
	ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, slug)
	return ctx
}

// ---- GET /v1/me/consent -------------------------------------------------------

func TestHandleGetConsent(t *testing.T) {
	happyStatus := consentStatus{
		PartnerID: vCaller,
		Username:  "sam",
		DataHeld:  dataHeld{InteractionCount: 5},
		ProcessingBases: []consentBasis{
			{Basis: "service_delivery", Mandatory: true, Granted: true},
			{Basis: "analytics", Mandatory: false, Granted: true},
		},
	}

	t.Run("success → 200", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{status: happyStatus})
		rec := httptest.NewRecorder()
		s.handleGetConsent(rec, consentReq(http.MethodGet, ""))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("store error → 500", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{getErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handleGetConsent(rec, consentReq(http.MethodGet, ""))
		assertCode(t, rec, http.StatusInternalServerError)
	})

	t.Run("store returns pgx.ErrNoRows → 404", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{getErr: pgx.ErrNoRows})
		rec := httptest.NewRecorder()
		s.handleGetConsent(rec, consentReq(http.MethodGet, ""))
		assertCode(t, rec, http.StatusNotFound)
	})

	t.Run("no caller in context → 401", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{status: happyStatus})
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v1/me/consent?collective_id=c0", nil)
		// No ctxKeyPartnerID — simulates a request that bypassed the middleware.
		r = r.WithContext(context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0"))
		s.handleGetConsent(rec, r)
		assertCode(t, rec, http.StatusUnauthorized)
	})
}

// ---- PUT /v1/me/consent -------------------------------------------------------

func TestHandlePutConsent(t *testing.T) {
	t.Run("valid analytics opt-out → 200", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{"preferences":[{"basis":"analytics","granted":false}]}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("valid training opt-out → 200", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{"preferences":[{"basis":"training","granted":false}]}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("multiple valid bases → 200", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut,
			`{"preferences":[{"basis":"analytics","granted":true},{"basis":"training","granted":false}]}`))
		assertCode(t, rec, http.StatusOK)
	})

	t.Run("service_delivery is not opt-out-able → 400", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{"preferences":[{"basis":"service_delivery","granted":false}]}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("unknown basis → 400", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{"preferences":[{"basis":"marketing","granted":false}]}`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("bad JSON → 400", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{bad json`))
		assertCode(t, rec, http.StatusBadRequest)
	})

	t.Run("upsert store error → 500", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{upsertErr: errors.New("db down")})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{"preferences":[{"basis":"analytics","granted":false}]}`))
		assertCode(t, rec, http.StatusInternalServerError)
	})

	t.Run("empty preferences list → 200 (no-op)", func(t *testing.T) {
		s := consentServer(&fakeConsentStore{})
		rec := httptest.NewRecorder()
		s.handlePutConsent(rec, consentReq(http.MethodPut, `{"preferences":[]}`))
		assertCode(t, rec, http.StatusOK)
	})
}

// The description shown beside the training preference is the guide's wording.
func TestTrainingDescriptionMatchesComplianceGuide(t *testing.T) {
	guide, err := os.ReadFile("../../docs/guides/compliance.md")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range staticBases {
		if b.basis == "training" && !strings.Contains(string(guide), "| **training** | "+b.description+" |") {
			t.Errorf("training description %q is not the compliance guide's wording", b.description)
		}
	}
}
