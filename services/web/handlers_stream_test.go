package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHandleDiscussionStreamRelay(t *testing.T) {
	t.Run("pipes the upstream stream to the browser as event-stream", func(t *testing.T) {
		gw := newFake()
		gw.streamBody = ": connected\n\nevent: message\ndata: 1\n\n"
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleDiscussionStreamRelay(rec, ctxReq(http.MethodGet, "/discussions/d1/stream", "", map[string]string{"id": "d1"}))

		if ct := rec.Header().Get("Content-Type"); ct != "text/event-stream" {
			t.Errorf("content-type = %q, want text/event-stream", ct)
		}
		if !strings.Contains(rec.Body.String(), "event: message") {
			t.Errorf("relayed body = %q, want the upstream events", rec.Body.String())
		}
		c := gw.lastTo(http.MethodGet, "/v1/discussions/d1/stream")
		if c == nil {
			t.Fatal("gateway stream was not opened")
		}
		if c.id.Bearer != "test.jwt.token" {
			t.Errorf("upstream stream bearer = %q, want the user's token", c.id.Bearer)
		}
	})

	t.Run("upstream non-200 surfaces as that status (browser falls back to polling)", func(t *testing.T) {
		gw := newFake()
		gw.streamStatus = http.StatusNotFound
		s := newTestServer(t, nil, gw, nil)
		rec := httptest.NewRecorder()
		s.handleDiscussionStreamRelay(rec, ctxReq(http.MethodGet, "/discussions/d1/stream", "", map[string]string{"id": "d1"}))
		if rec.Code != http.StatusNotFound {
			t.Errorf("code = %d, want 404 passed through", rec.Code)
		}
	})
}

func TestHandleNotificationStreamRelay(t *testing.T) {
	gw := newFake()
	gw.streamBody = "event: message\ndata: 1\n\n"
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleNotificationStreamRelay(rec, ctxReq(http.MethodGet, "/notifications/stream", "", nil))
	if !strings.Contains(rec.Body.String(), "event: message") {
		t.Errorf("relayed body = %q", rec.Body.String())
	}
	if gw.lastTo(http.MethodGet, "/v1/notifications/stream") == nil {
		t.Error("gateway notification stream was not opened")
	}
}

// TestStreamRoutes_DoNotRenewNearExpiryToken guards the routing, not just the
// middleware: both SSE relays are long-lived connections browsers reconnect
// on their own (tab refocus, backgrounding, retry-on-drop) with no real user
// activity behind it. If they were wired to requireAuth instead of
// requireAuthNoRefresh, every such reconnect would proactively renew the
// session's hard TTL right along with the access token — silently defeating
// the realm's idle timeout for as long as a tab merely sits open, the same
// failure mode the idle-tab liveness ping (session.go) was built to avoid.
// Driven through the real mux (srv.routes), not a direct handler call, so it
// actually proves the route registration in main.go, not just the helper.
func TestStreamRoutes_DoNotRenewNearExpiryToken(t *testing.T) {
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("stream reconnect must not call the token endpoint")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer keycloak.Close()

	gw := newFake()
	gw.streamBody = "event: message\ndata: 1\n\n"
	s := newTestServer(t, nil, gw, nil)
	s.issuer = keycloak.URL + "/realms/c0"
	s.clientID = "collective-platform"

	staleAccess := mintFakeJWT(time.Now().Add(10 * time.Second))
	sessID := s.newSession(staleAccess, "old-refresh-token", tPartner, tUser, tCollective,
		time.Now().Add(10*time.Second), time.Now().Add(time.Hour))

	mux := s.routes("")

	for _, target := range []string{"/discussions/d1/stream", "/notifications/stream"} {
		req := httptest.NewRequest(http.MethodGet, target, nil)
		req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if !strings.Contains(rec.Body.String(), "event: message") {
			t.Errorf("%s: relayed body = %q, want the upstream event (stream must still connect)", target, rec.Body.String())
		}
	}

	if sess := s.getSession(sessID); sess == nil || sess.AccessToken != staleAccess {
		t.Error("expected the original (unrefreshed) access token still on the session")
	}
}
