package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleAbout(t *testing.T) {
	newAboutServer := func(t *testing.T) *server {
		t.Helper()
		s := newTestServer(t, nil, nil, nil)
		s.version = "v0.5.2-9-gabcdef-dirty"
		s.commit = "abcdef123456"
		s.branch = "feat/version-output"
		s.publicBaseURL = "http://localhost:7500"
		s.gatewayPublicURL = "https://gw.example.com"
		s.registryURL = "http://localhost:7101"
		s.conciergeURL = "http://localhost:7200"
		s.issuer = "http://localhost:8080/realms/collective"
		return s
	}

	t.Run("200 renders version, branch, and commit for a standard user", func(t *testing.T) {
		s := newAboutServer(t)
		rec := httptest.NewRecorder()
		s.handleAbout(rec, ctxReq(http.MethodGet, "/about", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"v0.5.2-9-gabcdef-dirty", "abcdef123456", "feat/version-output", "http://localhost:7500", "https://gw.example.com"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
	})

	t.Run("admin fields hidden for non-admin session", func(t *testing.T) {
		s := newAboutServer(t)
		rec := httptest.NewRecorder()
		s.handleAbout(rec, ctxReq(http.MethodGet, "/about", "", nil))
		body := rec.Body.String()
		for _, hidden := range []string{"http://localhost:7101", "http://localhost:7200", "realms/collective"} {
			if strings.Contains(body, hidden) {
				t.Errorf("non-admin should not see %q", hidden)
			}
		}
	})

	t.Run("admin fields visible for collective admin session", func(t *testing.T) {
		s := newAboutServer(t)
		adminSess := &session{
			AccessToken:       "test.jwt.token",
			PartnerID:         tPartner,
			Username:          tUser,
			CollectiveID:      tCollective,
			IsCollectiveAdmin: true,
		}
		r := httptest.NewRequest(http.MethodGet, "/about", nil)
		r = r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, adminSess))
		rec := httptest.NewRecorder()
		s.handleAbout(rec, r)
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"http://localhost:7101", "http://localhost:7200", "realms/collective"} {
			if !strings.Contains(body, want) {
				t.Errorf("admin should see %q", want)
			}
		}
	})
}

// ---- handleAboutStatus (ADR-0174, #555) ------------------------------------

func TestHandleAboutStatus_Anonymous(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/status", http.StatusOK,
		`{"registry":"OK","meter":"OK","notifier":"OK","concierge":"OK","collective-mcp":"OK","web":"OK","security-scanner":"Bad","postgres":"OK","keycloak":"OK"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleAboutStatus(rec, ctxReq(http.MethodGet, "/about/status", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "registry") || !strings.Contains(body, "security-scanner") {
		t.Errorf("expected anonymous rows for every key service, got: %s", body)
	}
	// Anonymous shape must never render admin-only detail columns.
	for _, leak := range []string{"latency_ms", "http_status", "Reachable"} {
		if strings.Contains(body, leak) {
			t.Errorf("anonymous fragment leaked %q", leak)
		}
	}
}

func TestHandleAboutStatus_Admin(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/status", http.StatusOK,
		`[{"service":"registry","status":"OK","reachable":true,"http_status":200,"latency_ms":5},`+
			`{"service":"security-scanner","status":"Bad","reachable":false,"error":"security_scanner_url not configured"}]`)
	s := newTestServer(t, nil, gw, nil)
	adminSess := &session{AccessToken: "test.jwt.token", IsCollectiveAdmin: true}
	r := httptest.NewRequest(http.MethodGet, "/about/status", nil)
	r = r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, adminSess))
	rec := httptest.NewRecorder()
	s.handleAboutStatus(rec, r)

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "security_scanner_url not configured") {
		t.Errorf("admin fragment should surface the service's own error detail, got: %s", body)
	}
	if !strings.Contains(body, "5ms") {
		t.Errorf("admin fragment should surface latency, got: %s", body)
	}
	// Forward the caller's own token — the gateway alone decides the tier.
	if got := gw.lastTo(http.MethodGet, "/v1/status"); got == nil || got.id.Bearer != "test.jwt.token" {
		t.Errorf("expected admin session's bearer token forwarded to the gateway")
	}
}

func TestHandleAboutStatus_GatewayUnreachable(t *testing.T) {
	gw := newFake().onErr(http.MethodGet, "/v1/status", context.DeadlineExceeded)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleAboutStatus(rec, ctxReq(http.MethodGet, "/about/status", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200 (fragment always renders, never 5xx)", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Couldn't reach the status check") {
		t.Errorf("expected the unknown/retry state, got: %s", rec.Body.String())
	}
}

func TestHandleAboutStatus(t *testing.T) {
	anonBody := `{"registry":"OK","meter":"OK","notifier":"OK","concierge":"OK","collective-mcp":"OK","web":"OK","security-scanner":"OK","postgres":"OK","keycloak":"Bad"}`
	adminBody := `[{"service":"registry","status":"OK","reachable":true,"http_status":200,"latency_ms":4},{"service":"postgres","status":"Bad","reachable":false,"error":"connection refused"}]`

	t.Run("anonymous shape renders OK/Bad table", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/status", http.StatusOK, anonBody)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAboutStatus(rec, ctxReq(http.MethodGet, "/about/status", "", nil))
		body := rec.Body.String()
		if !strings.Contains(body, "registry") || !strings.Contains(body, "Bad") {
			t.Errorf("anon fragment missing service rows: %s", body)
		}
		if strings.Contains(body, "latency") || strings.Contains(body, "Error") {
			t.Errorf("anon fragment must not render admin columns")
		}
	})

	t.Run("admin session gets detail table and forwards its bearer", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/status", http.StatusOK, adminBody)
		s := newTestServer(t, nil, gw, nil)
		sess := &session{AccessToken: "admin.jwt", PartnerID: tPartner, Username: tUser, CollectiveID: tCollective, IsCollectiveAdmin: true}
		rec := httptest.NewRecorder()
		s.handleAboutStatus(rec, ctxReqSession(http.MethodGet, "/about/status", "", sess))
		body := rec.Body.String()
		if !strings.Contains(body, "connection refused") || !strings.Contains(body, "4ms") {
			t.Errorf("admin fragment missing detail columns: %s", body)
		}
		if len(gw.seen) == 0 || gw.seen[0].id.Bearer != "admin.jwt" {
			t.Errorf("gateway call did not forward the session bearer")
		}
	})

	t.Run("gateway unreachable renders neutral Unknown state", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/status", http.StatusBadGateway, "")
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAboutStatus(rec, ctxReq(http.MethodGet, "/about/status", "", nil))
		if !strings.Contains(rec.Body.String(), "retrying") {
			t.Errorf("expected the Unknown/retrying alert")
		}
	})

	// Regression: the polled fragment must never carry its own hx-trigger —
	// the page's wrapper polls and swaps innerHTML. A self-triggering
	// outerHTML fragment re-fires `load` on every swap, turning the 30s poll
	// into a request-per-round-trip flood against /v1/status (seen live:
	// gateway hammered every ~30ms, each hit fanning out 9 health checks).
	t.Run("fragment carries no hx attributes", func(t *testing.T) {
		gw := newFake().on(http.MethodGet, "/v1/status", http.StatusOK, anonBody)
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleAboutStatus(rec, ctxReq(http.MethodGet, "/about/status", "", nil))
		if strings.Contains(rec.Body.String(), "hx-trigger") {
			t.Fatalf("fragment must not self-trigger; polling belongs to the page wrapper only")
		}
	})
}
