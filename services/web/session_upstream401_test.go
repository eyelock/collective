package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSessionPing_ExpiredSession_RedirectsToLogin covers the idle-tab liveness
// poll (base.html hx-trigger="every 60s" -> /session/ping): a tab left open
// with no other activity never issues a request on its own, so a session that
// simply expires (local TTL, no upstream call involved) would otherwise sit
// there undetected until the Partner next interacts. The poll must still go
// through requireAuth so an expired session redirects on its own.
func TestSessionPing_ExpiredSession_RedirectsToLogin(t *testing.T) {
	s := newTestServer(t, newFake(), nil, nil)
	sessID := s.newSession("tok", "", tPartner, tUser, tCollective, time.Time{}, time.Now().Add(-time.Minute))

	handler := s.requireAuthNoRefresh(s.handleSessionPing)
	req := httptest.NewRequest(http.MethodGet, "/session/ping", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()

	handler(rec, req)

	if loc := rec.Header().Get("HX-Redirect"); loc == "" {
		t.Fatalf("HX-Redirect header = %q, want a /login redirect", loc)
	}
}

// TestRenderAdmin_UpstreamRejects401_LogsOutInsteadOfInlineError guards the
// admin console gate: when the registry access token is rejected mid-session
// (401), the Partner must be sent through the on401FromUpstream login flow,
// not shown a raw "members fetch failed (401)" error inline on a page that
// still believes it's authenticated.
func TestRenderAdmin_UpstreamRejects401_LogsOutInsteadOfInlineError(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/admin/members", http.StatusUnauthorized, `{"error":"unauthorized"}`)
	s := newTestServer(t, reg, nil, nil)

	req := ctxReq(http.MethodGet, "/admin", "", nil)
	rec := httptest.NewRecorder()

	s.renderAdmin(rec, req, testSession(), AdminPage{})

	if rec.Code != http.StatusFound {
		t.Fatalf("code = %d, want 302 (redirect to login)", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc == "" {
		t.Error("expected Location header pointing at /login")
	}
}

// TestRegistryCall_UpstreamRejects401_PanicsForRequireAuthToRecover covers the
// registryCall choke point (handlers_agents.go): every requireAuth-wrapped
// handler that writes via registryCall/gatewayCall/meterCall/conciergeCall —
// proxyAndRedirect, projectWrite, and ~90 others — gets the login redirect for
// free from requireAuth's recover, not from a per-call-site status check (see
// requireAuth in session.go for the rationale). Driven end-to-end through a
// real registered route (handleCardArchive → proxyAndRedirect → registryCall)
// wrapped in requireAuth with a real session cookie, exactly as production
// serves it — not a direct call to the unwrapped handler, which would panic
// uncaught outside requireAuth's recover.
func TestRegistryCall_UpstreamRejects401_PanicsForRequireAuthToRecover(t *testing.T) {
	reg := newFake().on(http.MethodDelete, "/v1/cards/card1", http.StatusUnauthorized, `{"error":"unauthorized"}`)
	s := newTestServer(t, reg, nil, nil)
	sessID := s.newSession("tok", "", tPartner, tUser, tCollective, time.Time{}, time.Now().Add(time.Hour))

	handler := s.requireAuth(s.handleCardArchive)
	req := httptest.NewRequest(http.MethodPost, "/network/cards/card1/archive", nil)
	req.SetPathValue("id", "card1")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("code = %d, want 302 (redirect to login)", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc == "" || loc == "/network?notice=card+removed" {
		t.Errorf("Location = %q, want a /login redirect, not the success redirect", loc)
	}
	if s.getSession(sessID) != nil {
		t.Error("session should be dropped after an upstream 401")
	}
}

// TestGatewayCall_UpstreamRejects401_PanicsForRequireAuthToRecover is the
// gatewayCall-choke-point sibling of the registryCall test above, driven
// through a real project-write route (handleProjectMemberAdd → projectWrite
// → registryCall — same choke point, different peer path).
func TestGatewayCall_UpstreamRejects401_PanicsForRequireAuthToRecover(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/projects/acme/members", http.StatusUnauthorized, `{"error":"unauthorized"}`)
	s := newTestServer(t, reg, nil, nil)
	sessID := s.newSession("tok", "", tPartner, tUser, tCollective, time.Time{}, time.Now().Add(time.Hour))

	handler := s.requireAuth(s.handleProjectMemberAdd)
	req := httptest.NewRequest(http.MethodPost, "/projects/acme/members", strings.NewReader("username=bob"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.SetPathValue("slug", "acme")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()

	handler(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("code = %d, want 302 (redirect to login)", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc == "" || loc == "/projects/acme" {
		t.Errorf("Location = %q, want a /login redirect, not the success redirect", loc)
	}
}
