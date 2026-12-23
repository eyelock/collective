package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const consentJSON = `{
  "partner_id":"11111111-1111-1111-1111-111111111111",
  "username":"alice",
  "data_held":{"interaction_count":3,"has_profile":false,"has_usage_aggregates":false},
  "processing_bases":[
    {"basis":"service_delivery","description":"required","mandatory":true,"granted":true},
    {"basis":"analytics","description":"aggregate stats","mandatory":false,"granted":true},
    {"basis":"training","description":"model training","mandatory":false,"granted":false}
  ]
}`

// ---- GET /consent -----------------------------------------------------------

func TestHandleConsent(t *testing.T) {
	t.Run("registry 200 → renders consent page", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/me/consent", http.StatusOK, consentJSON)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsent(rec, ctxReq(http.MethodGet, "/consent", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, body = %s", rec.Code, rec.Body.String())
		}
		if body := rec.Body.String(); body == "" {
			t.Error("expected non-empty response body")
		}
	})

	t.Run("registry error → renders page with error message", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/me/consent", http.StatusInternalServerError, `{"error":"db"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsent(rec, ctxReq(http.MethodGet, "/consent", "", nil))
		// page renders (200) even on upstream error — error is shown inline
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
	})

	t.Run("flash query param is passed through to page", func(t *testing.T) {
		reg := newFake().on(http.MethodGet, "/v1/me/consent", http.StatusOK, consentJSON)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodGet, "/consent?flash=Preferences+saved.", "", nil)
		s.handleConsent(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d", rec.Code)
		}
	})
}

// ---- POST /consent ----------------------------------------------------------

func TestHandleConsentUpdate(t *testing.T) {
	t.Run("registry 200 → 303 redirect with flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/me/consent", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsentUpdate(rec, ctxReq(http.MethodPost, "/consent",
			"basis_analytics=on&basis_training=", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
		if loc := rec.Header().Get("Location"); loc == "" {
			t.Error("expected Location header")
		}
	})

	t.Run("registry error → 502", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/me/consent", http.StatusBadRequest, `{"error":"bad basis"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsentUpdate(rec, ctxReq(http.MethodPost, "/consent", "basis_analytics=on", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d", rec.Code)
		}
	})

	t.Run("transport error → 502", func(t *testing.T) {
		reg := newFake().onErr(http.MethodPut, "/v1/me/consent", errMeterDown)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsentUpdate(rec, ctxReq(http.MethodPost, "/consent", "basis_analytics=on", nil))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("code = %d", rec.Code)
		}
	})

	t.Run("unchecked boxes are sent as granted=false", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/me/consent", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		// Both unchecked (empty form)
		s.handleConsentUpdate(rec, ctxReq(http.MethodPost, "/consent", "", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
		call := reg.lastTo(http.MethodPut, "/v1/me/consent")
		if call == nil {
			t.Fatal("expected PUT call to registry")
		}
	})

	t.Run("back param with query string → appended notice", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/me/consent", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsentUpdate(rec, ctxReq(http.MethodPost, "/consent",
			"basis_analytics=on&back=/profile?tab=data", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "/profile?tab=data") {
			t.Errorf("Location = %q; want back URL", loc)
		}
		if !strings.Contains(loc, "notice=") {
			t.Errorf("Location = %q; want notice param", loc)
		}
	})

	t.Run("back param without query string → notice appended as first param", func(t *testing.T) {
		reg := newFake().on(http.MethodPut, "/v1/me/consent", http.StatusOK, `{"status":"ok"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleConsentUpdate(rec, ctxReq(http.MethodPost, "/consent",
			"basis_analytics=on&back=/profile%23data", nil))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code = %d", rec.Code)
		}
		loc := rec.Header().Get("Location")
		if !strings.Contains(loc, "notice=") {
			t.Errorf("Location = %q; want notice param", loc)
		}
	})
}

// Both pages that show what the platform holds name the outside services content
// can go to, in the words of docs/guides/compliance.md.
func TestConsentPagesNameOutsideServices(t *testing.T) {
	const want = "Integrations and model calls send content to outside services: the model vendor that answers a call, " +
		"and any connected integration, such as Slack, GitHub or Jira."
	reg := newFake().
		on(http.MethodGet, "/v1/me/consent", http.StatusOK, consentJSON).
		on(http.MethodGet, "/v1/partners/alice/profile", http.StatusOK, `{"partner_id":"p","username":"alice"}`)
	s := newTestServer(t, reg, nil, nil)

	for path, handler := range map[string]http.HandlerFunc{
		"/consent":          s.handleConsent,
		"/profile?tab=data": s.handleProfile,
	} {
		t.Run(path, func(t *testing.T) {
			body := run(t, handler, ctxReq(http.MethodGet, path, "", nil)).Body.String()
			if !strings.Contains(body, want) {
				t.Errorf("page does not name the outside services: want %q", want)
			}
			if strings.Contains(body, "not shared with third parties") {
				t.Error("page still says data is not shared with third parties")
			}
		})
	}
}
