package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// mintFakeJWT builds a minimal unsigned JWT with the given exp so tokenExpiry
// can parse it. Signature segment is a stub — we never verify it here.
func mintFakeJWT(exp time.Time) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{"exp": exp.Unix(), "sub": "u1"})
	payload := base64.RawURLEncoding.EncodeToString(claims)
	return header + "." + payload + ".sig"
}

// ---- tokenExpiry helper -------------------------------------------------------

func TestTokenExpiry(t *testing.T) {
	t.Run("valid JWT returns exp", func(t *testing.T) {
		want := time.Now().Add(15 * time.Minute).Truncate(time.Second)
		tok := mintFakeJWT(want)
		got := tokenExpiry(tok)
		if !got.Equal(want) {
			t.Errorf("tokenExpiry = %v, want %v", got, want)
		}
	})
	t.Run("garbage input returns zero", func(t *testing.T) {
		if !tokenExpiry("not.a.jwt").IsZero() {
			t.Error("expected zero time for malformed token")
		}
		if !tokenExpiry("").IsZero() {
			t.Error("expected zero time for empty token")
		}
	})
}

// ---- proactive refresh in requireAuth ----------------------------------------

func TestRequireAuth_ProactiveRefresh(t *testing.T) {
	// Build a fake Keycloak token endpoint that returns a fresh access token.
	freshAccess := mintFakeJWT(time.Now().Add(15 * time.Minute))
	freshRefresh := "new-refresh-token"
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/realms/c0/protocol/openid-connect/token" {
			http.NotFound(w, r)
			return
		}
		if r.FormValue("grant_type") != "refresh_token" || r.FormValue("refresh_token") != "old-refresh-token" {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":       freshAccess,
			"refresh_token":      freshRefresh,
			"expires_in":         900,
			"refresh_expires_in": 36000,
		})
	}))
	defer keycloak.Close()

	s := newTestServer(t, nil, nil, nil)
	s.issuer = keycloak.URL + "/realms/c0"
	s.clientID = "collective-platform"

	// Plant a session whose access token is about to expire.
	staleAccess := mintFakeJWT(time.Now().Add(10 * time.Second))
	sessID := s.newSession(staleAccess, "old-refresh-token", "p1", "alice", "c0",
		time.Now().Add(10*time.Second), time.Now().Add(time.Hour))

	called := false
	handler := s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		called = true
		sess := sessionFrom(r.Context())
		if sess == nil {
			t.Error("session missing from context after refresh")
			return
		}
		if sess.AccessToken != freshAccess {
			t.Errorf("AccessToken = %q, want fresh token", sess.AccessToken)
		}
		if sess.RefreshToken != freshRefresh {
			t.Errorf("RefreshToken = %q, want %q", sess.RefreshToken, freshRefresh)
		}
	})

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()
	handler(rec, req)

	if !called {
		t.Error("inner handler was not called — requireAuth may have redirected")
	}
	if rec.Code == http.StatusFound {
		t.Errorf("got redirect %s, want handler to be called", rec.Header().Get("Location"))
	}
}

// TestRequireAuthNoRefresh_DoesNotRenewNearExpiryToken guards the idle-tab
// liveness poll's core property: unlike requireAuth, it must NOT proactively
// refresh a token that's about to expire, even though the session is
// otherwise still valid. If it did, a background poll on an open-but-idle tab
// would keep renewing the access token — and Keycloak's SSO idle-timeout
// clock along with it — forever, silently defeating any realm idle-timeout
// policy. The fake Keycloak endpoint here fails the test outright if hit.
func TestRequireAuthNoRefresh_DoesNotRenewNearExpiryToken(t *testing.T) {
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("requireAuthNoRefresh must not call the token endpoint")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer keycloak.Close()

	s := newTestServer(t, nil, nil, nil)
	s.issuer = keycloak.URL + "/realms/c0"
	s.clientID = "collective-platform"

	staleAccess := mintFakeJWT(time.Now().Add(10 * time.Second))
	sessID := s.newSession(staleAccess, "old-refresh-token", "p1", "alice", "c0",
		time.Now().Add(10*time.Second), time.Now().Add(time.Hour))

	called := false
	handler := s.requireAuthNoRefresh(func(w http.ResponseWriter, r *http.Request) {
		called = true
		sess := sessionFrom(r.Context())
		if sess == nil || sess.AccessToken != staleAccess {
			t.Error("expected the original (unrefreshed) access token still on the session")
		}
	})

	req := httptest.NewRequest(http.MethodGet, "/session/ping", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()
	handler(rec, req)

	if !called {
		t.Error("inner handler was not called — requireAuthNoRefresh may have redirected")
	}
}

func TestRequireAuth_RefreshFail_RedirectsToLogin(t *testing.T) {
	// Keycloak rejects the refresh token.
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusUnauthorized)
	}))
	defer keycloak.Close()

	s := newTestServer(t, nil, nil, nil)
	s.issuer = keycloak.URL + "/realms/c0"
	s.clientID = "collective-platform"

	sessID := s.newSession(mintFakeJWT(time.Now().Add(5*time.Second)), "bad-refresh", "p1", "alice", "c0",
		time.Now().Add(5*time.Second), time.Now().Add(time.Hour))

	called := false
	handler := s.requireAuth(func(w http.ResponseWriter, r *http.Request) { called = true })

	req := httptest.NewRequest(http.MethodGet, "/home", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()
	handler(rec, req)

	if called {
		t.Error("inner handler must not be called after refresh failure")
	}
	if rec.Code != http.StatusFound {
		t.Fatalf("code = %d, want 302", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc == "" {
		t.Error("expected redirect to /login, got no Location header")
	}
	// Session must be dropped.
	if s.getSession(sessID) != nil {
		t.Error("session should be dropped after refresh failure")
	}
}

// TestRequireAuth_RefreshFail_HtmxRequest_HXRedirect guards against the
// mid-session-expiry bug where an htmx poll (e.g. skill eval-run status)
// transparently followed a plain 302 to /login and swapped the resulting
// Keycloak login HTML into a fragment on the still-visible, stale page. htmx
// requests must get HX-Redirect so the browser navigates fully away instead.
func TestRequireAuth_RefreshFail_HtmxRequest_HXRedirect(t *testing.T) {
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, `{"error":"invalid_grant"}`, http.StatusUnauthorized)
	}))
	defer keycloak.Close()

	s := newTestServer(t, nil, nil, nil)
	s.issuer = keycloak.URL + "/realms/c0"
	s.clientID = "collective-platform"

	sessID := s.newSession(mintFakeJWT(time.Now().Add(5*time.Second)), "bad-refresh", "p1", "alice", "c0",
		time.Now().Add(5*time.Second), time.Now().Add(time.Hour))

	handler := s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		t.Error("inner handler must not be called after refresh failure")
	})

	req := httptest.NewRequest(http.MethodGet, "/workspaces/kai/skills/1/eval-runs/2", nil)
	req.Header.Set("HX-Request", "true")
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("htmx refresh-fail: code = %d, want 200 (not a raw redirect)", rec.Code)
	}
	if hx := rec.Header().Get("HX-Redirect"); hx == "" {
		t.Error("htmx refresh-fail: expected HX-Redirect header so the full page navigates to /login")
	}
	if s.getSession(sessID) != nil {
		t.Error("session should be dropped after refresh failure")
	}
}

// TestRequireAuth_MissingCookie_HtmxRequest_HXRedirect covers the plain
// cookie-miss/invalid-session branches of requireAuth for htmx requests.
func TestRequireAuth_MissingCookie_HtmxRequest_HXRedirect(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	handler := s.requireAuth(func(w http.ResponseWriter, r *http.Request) {
		t.Error("inner handler must not be called with no session cookie")
	})

	req := httptest.NewRequest(http.MethodGet, "/workspaces/kai/skills/1/eval-runs/2", nil)
	req.Header.Set("HX-Request", "true")
	rec := httptest.NewRecorder()
	handler(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("htmx no-cookie: code = %d, want 200 (not a raw redirect)", rec.Code)
	}
	if hx := rec.Header().Get("HX-Redirect"); hx == "" {
		t.Error("htmx no-cookie: expected HX-Redirect header so the full page navigates to /login")
	}
}

func TestRequireAuth_MemberSession_NoRefresh(t *testing.T) {
	// A member session with no refresh token must not attempt any HTTP call.
	// If it did, we'd get a connection-refused (no server is started).
	s := newTestServer(t, nil, nil, nil)
	s.issuer = "http://127.0.0.1:0/realms/c0" // invalid — would fail if called

	memberToken := mintFakeJWT(time.Now().Add(12 * time.Hour))
	exp := time.Now().Add(12 * time.Hour)
	sessID := s.newSession(memberToken, "", "p1", "alice", "c0", exp, exp)
	// Mark it as a member session directly (activation handler sets IsMember).
	s.mu.Lock()
	s.sessions[sessID].IsMember = true
	s.mu.Unlock()

	// Manually set TokenExpiry within 30s to ensure we'd trigger refresh IF
	// the member check weren't there.
	s.mu.Lock()
	s.sessions[sessID].TokenExpiry = time.Now().Add(5 * time.Second)
	s.mu.Unlock()

	called := false
	handler := s.requireAuth(func(w http.ResponseWriter, r *http.Request) { called = true })

	req := httptest.NewRequest(http.MethodGet, "/associate", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()
	handler(rec, req)

	if !called {
		t.Error("member session handler must be called without refresh attempt")
	}
	if rec.Code == http.StatusFound {
		t.Errorf("member session redirected unexpectedly to %s", rec.Header().Get("Location"))
	}
}

// ---- on401FromUpstream -------------------------------------------------------

func TestOn401FromUpstream_PlainRequest(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	sessID := s.newSession("tok", "", "p1", "alice", "c0", time.Time{}, time.Now().Add(time.Hour))

	req := httptest.NewRequest(http.MethodGet, "/home", nil)
	ctx := req.Context()
	ctx = contextWithSessionID(ctx, sessID) // inject session ID as requireAuth would
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	s.on401FromUpstream(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("code = %d, want 302", rec.Code)
	}
	if s.getSession(sessID) != nil {
		t.Error("session should be dropped")
	}
}

func TestOn401FromUpstream_HtmxRequest(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	sessID := s.newSession("tok", "", "p1", "alice", "c0", time.Time{}, time.Now().Add(time.Hour))

	req := httptest.NewRequest(http.MethodPost, "/concierge/ask", nil)
	req.Header.Set("HX-Request", "true")
	ctx := contextWithSessionID(req.Context(), sessID)
	req = req.WithContext(ctx)

	rec := httptest.NewRecorder()
	s.on401FromUpstream(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("htmx 401: code = %d, want 200", rec.Code)
	}
	if hx := rec.Header().Get("HX-Redirect"); hx == "" {
		t.Error("htmx 401: expected HX-Redirect header")
	}
	if s.getSession(sessID) != nil {
		t.Error("session should be dropped")
	}
}

// ---- session cap (no sliding expiry) -----------------------------------------

func TestSessionNoSlidingExpiry(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	cap := time.Now().Add(2 * time.Hour)
	id := s.newSession("tok", "", "p1", "alice", "c0", time.Time{}, cap)

	// Multiple reads must not push Expires beyond cap.
	for range 5 {
		sess := s.getSession(id)
		if sess == nil {
			t.Fatal("session evicted prematurely")
		}
		if sess.Expires.After(cap.Add(time.Second)) {
			t.Errorf("Expires slid past cap: %v > %v", sess.Expires, cap)
		}
	}
}

// contextWithSessionID injects a session ID as requireAuth would, so tests for
// on401FromUpstream can trigger the drop-and-redirect path.
func contextWithSessionID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, sessionIDCtxKey{}, id)
}
