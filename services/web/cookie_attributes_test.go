package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"
)

// TestCookieAttributes drives every place the web writes a cookie, for a site
// served over https and over plain http.
func TestCookieAttributes(t *testing.T) {
	signIn := fakeSignIn(t)

	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.FormValue("refresh_token") != "good" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"a.b.c","expires_in":60,"refresh_expires_in":600}`))
	}))
	t.Cleanup(idp.Close)

	for _, mode := range []struct {
		name      string
		publicURL string
		forwarded string
		secure    bool
	}{
		{name: "https", publicURL: "https://web.example", secure: true},
		{name: "plain http", publicURL: "http://localhost:7500"},
		{name: "plain http through a proxy", publicURL: "http://web.example", forwarded: "http"},
		{name: "https proxy, http setting", publicURL: "http://localhost:7500", forwarded: "https", secure: true},
		{name: "no scheme in setting", publicURL: "web.example", secure: true},
	} {
		t.Run(mode.name, func(t *testing.T) {
			srv := newTestServer(t, nil, nil, nil)
			signIn(t, srv, "") // points the server at the fake issuer
			signInIssuer := srv.issuer
			srv.publicBaseURL = mode.publicURL

			request := func(method, target string, cookies ...*http.Cookie) *http.Request {
				r := httptest.NewRequest(method, target, nil)
				if mode.forwarded != "" {
					r.Header.Set("X-Forwarded-Proto", mode.forwarded)
				}
				for _, c := range cookies {
					r.AddCookie(c)
				}
				return r
			}
			check := func(step string, rec *httptest.ResponseRecorder, names ...string) []*http.Cookie {
				t.Helper()
				got := rec.Result().Cookies()
				if len(got) != len(names) {
					t.Fatalf("%s: got %d cookies, want %v", step, len(got), names)
				}
				for i, c := range got {
					if c.Name != names[i] {
						t.Errorf("%s: cookie %d is %q, want %q", step, i, c.Name, names[i])
					}
					if !c.HttpOnly || c.Secure != mode.secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" {
						t.Errorf("%s: %s: HttpOnly=%v Secure=%v SameSite=%v Path=%q, want true %v Lax /",
							step, c.Name, c.HttpOnly, c.Secure, c.SameSite, c.Path, mode.secure)
					}
				}
				return got
			}

			rec := httptest.NewRecorder()
			srv.handleLogin(rec, request(http.MethodGet, "/login?next=/questions"))
			next := check("login", rec, "col_next")
			authURL, err := url.Parse(rec.Header().Get("Location"))
			if err != nil {
				t.Fatal(err)
			}
			cb := request(http.MethodGet, "/oauth/callback?code=c&state="+authURL.Query().Get("state"), next...)
			rec = httptest.NewRecorder()
			srv.handleOAuthCallback(rec, cb)
			signedIn := check("callback", rec, sessionCookieName, "col_next")[:1]

			rec = httptest.NewRecorder()
			srv.handleLogout(rec, request(http.MethodGet, "/logout", signedIn...))
			check("logout", rec, sessionCookieName)

			rec = httptest.NewRecorder()
			srv.resolveSessionCookie(rec, request(http.MethodGet, "/", signedIn...))
			check("unknown session", rec, sessionCookieName)

			id := srv.newSession("t", "", tPartner, tUser, tCollective, time.Time{}, time.Time{})
			r := request(http.MethodGet, "/", &http.Cookie{Name: sessionCookieName, Value: id})
			r = r.WithContext(context.WithValue(r.Context(), collectiveCtxKey{},
				&collectiveOIDC{Slug: "another", PublicBaseURL: mode.publicURL}))
			rec = httptest.NewRecorder()
			srv.resolveSessionCookie(rec, r)
			check("session of another collective", rec, sessionCookieName)

			rec = httptest.NewRecorder()
			srv.on401FromUpstream(rec, request(http.MethodGet, "/"))
			check("upstream 401", rec, sessionCookieName)

			srv.issuer = idp.URL
			rec = httptest.NewRecorder()
			if !srv.tryRefreshToken(rec, request(http.MethodGet, "/"), "id", &session{RefreshToken: "good"}) {
				t.Fatal("refresh failed")
			}
			check("refresh", rec, sessionCookieName)
			rec = httptest.NewRecorder()
			if srv.tryRefreshToken(rec, request(http.MethodGet, "/"), "id", &session{RefreshToken: "bad"}) {
				t.Fatal("refresh succeeded")
			}
			check("refused refresh", rec, sessionCookieName)
			srv.issuer = signInIssuer

			for _, h := range []http.HandlerFunc{srv.handleOnboardingDismiss, srv.handleOnboardingRestore} {
				r := request(http.MethodPost, "/onboarding")
				r = r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, testSession()))
				rec = httptest.NewRecorder()
				h(rec, r)
				check("onboarding", rec, onboardDismissCookie)
			}
		})
	}
}
