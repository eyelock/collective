package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// TestIdleSessionLifecycle_TabLeftOpen simulates the exact scenario the maintainer
// couldn't get to manifest by hand: a tab left open, doing nothing but
// reconnecting its SSE streams (browser tab-refocus / backgrounding /
// retry-on-drop, no real clicks), across a session whose hard TTL
// (session.Expires, standing in for the realm's idle timeout — 1h in dev)
// eventually elapses. The test never waits for that: it gives the session an
// hour, then moves Expires into the past, so a slow machine can't change the
// outcome.
//
// It proves, through the real mux (srv.routes), not direct handler calls:
//  1. Stream reconnects succeed while the session is alive, leave Expires
//     where it was, and never call the token endpoint (they must not silently
//     renew Expires — that's the bug fixed by routing streams through
//     requireAuthNoRefresh instead of requireAuth).
//  2. Once Expires has actually passed, /session/ping (the idle-tab
//     liveness poll) notices on its next 60s-simulated tick and both
//     redirects the browser and drops the server-side session.
//  3. A stream reconnect attempted after that point is rejected too (a
//     dead session can't be resurrected by a stream retry).
func TestIdleSessionLifecycle_TabLeftOpen(t *testing.T) {
	keycloak := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("no route in this lifecycle should ever call the token endpoint")
		http.Error(w, "unexpected", http.StatusInternalServerError)
	}))
	defer keycloak.Close()

	gw := newFake()
	gw.streamBody = "event: message\ndata: 1\n\n"
	s := newTestServer(t, nil, gw, nil)
	s.issuer = keycloak.URL + "/realms/c0"
	s.clientID = "collective-platform"

	staleAccess := mintFakeJWT(time.Now().Add(5 * time.Second)) // access token itself is near-expiry the whole test
	expires := time.Now().Add(time.Hour)
	sessID := s.newSession(staleAccess, "old-refresh-token", tPartner, tUser, tCollective,
		time.Now().Add(5*time.Second), expires)

	mux := s.routes("")

	streamOnce := func() (ok bool) {
		for _, target := range []string{"/discussions/d1/stream", "/notifications/stream"} {
			req := httptest.NewRequest(http.MethodGet, target, nil)
			req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if !strings.Contains(rec.Body.String(), "event: message") {
				return false
			}
		}
		return true
	}

	// Reconnect the streams a few times while the session is still alive —
	// mimics a tab idly reconnecting for a while before the TTL elapses.
	for range 3 {
		if !streamOnce() {
			t.Fatal("stream reconnect failed before the session's TTL elapsed — should still be alive")
		}
	}
	sess := s.getSession(sessID)
	if sess == nil || sess.AccessToken != staleAccess {
		t.Fatal("session's access token was refreshed by a stream reconnect — Expires may have been silently renewed")
	}
	if !sess.Expires.Equal(expires) {
		t.Fatalf("stream reconnect moved Expires from %v to %v", expires, sess.Expires)
	}

	// Cross the TTL boundary.
	s.mu.Lock()
	sess.Expires = time.Now().Add(-time.Second)
	s.mu.Unlock()

	// The idle-tab liveness poll fires next (hx-trigger="every 60s" in
	// production; here it's just the next simulated tick) and must catch it.
	pingReq := httptest.NewRequest(http.MethodGet, "/session/ping", nil)
	pingReq.Header.Set("HX-Request", "true")
	pingReq.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	pingRec := httptest.NewRecorder()
	mux.ServeHTTP(pingRec, pingReq)

	if loc := pingRec.Header().Get("HX-Redirect"); loc == "" {
		t.Fatalf("HX-Redirect header = %q, want a /login redirect once the TTL has elapsed", loc)
	}
	// Read the map itself: getSession would delete an expired session, hiding a
	// ping that left it behind.
	s.mu.Lock()
	_, kept := s.sessions[sessID]
	s.mu.Unlock()
	if kept {
		t.Error("session should be gone server-side once its TTL has elapsed")
	}

	// A stream reconnect attempted after expiry must not resurrect it or
	// leak any content — the browser's EventSource gets a redirect (no
	// HX-Request header on a native EventSource), not a live stream.
	req := httptest.NewRequest(http.MethodGet, "/discussions/d1/stream", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessID})
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusFound {
		t.Errorf("post-expiry stream reconnect code = %d, want %d (redirect to login)", rec.Code, http.StatusFound)
	}
	if strings.Contains(rec.Body.String(), "event: message") {
		t.Error("post-expiry stream reconnect leaked live content instead of redirecting")
	}
}

// redirectToLogin must send an htmx partial's user back to the PAGE they were
// on (HX-Current-URL), never to the fragment's own URL — a silent SSO re-auth
// would otherwise land the browser top-level on a raw fragment like
// /notifications/badge (seen live after a web restart wiped sessions mid-poll).
func TestRedirectToLogin_HtmxPartialUsesCurrentPage(t *testing.T) {
	cases := []struct {
		name, currentURL, wantNext string
	}{
		{"badge poll from dashboard", "http://localhost:7500/?show=needs", "/?show=needs"},
		{"poll from admin tab", "http://localhost:7500/admin", "/admin"},
		{"missing header falls back to root", "", "/"},
		{"unparseable header falls back to root", "://bad", "/"},
		{"forged absolute URL keeps only path+query", "https://evil.example/steal?x=1", "/steal?x=1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/notifications/badge", nil)
			req.Header.Set("HX-Request", "true")
			if tc.currentURL != "" {
				req.Header.Set("HX-Current-URL", tc.currentURL)
			}
			rec := httptest.NewRecorder()
			redirectToLogin(rec, req)
			want := "/login?next=" + url.QueryEscape(tc.wantNext)
			if got := rec.Header().Get("HX-Redirect"); got != want {
				t.Errorf("HX-Redirect = %q, want %q", got, want)
			}
		})
	}

	// A plain (non-htmx) navigation still round-trips its own URL.
	req := httptest.NewRequest(http.MethodGet, "/network", nil)
	rec := httptest.NewRecorder()
	redirectToLogin(rec, req)
	if loc := rec.Header().Get("Location"); loc != "/login?next="+url.QueryEscape("/network") {
		t.Errorf("Location = %q, want /login?next=%%2Fnetwork", loc)
	}
}
