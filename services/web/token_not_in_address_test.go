package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A new token is shown once, on the page, and never put in an address: addresses
// are kept in browser history and in the proxy's access log.
func TestNewToken_IsShownOnceAndNeverInAnAddress(t *testing.T) {
	const secret = "s3cret-value"
	reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/tokens", 200, `{"token":"`+secret+`","id":"t1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/tokens", 200, `{"tokens":[]}`)
	feed := `{"status":"ok","has_token":true,"token":"` + secret + `","feed_url":"https://example.com/schedule/feed/` + secret + `.ics"}`
	gw := newFake().on(http.MethodPost, "/v1/schedule/feed-token", 200, feed)
	gw.on(http.MethodPost, "/v1/schedule/feed-token/rotate", 200, feed)
	gw.on(http.MethodGet, "/v1/schedule/availability", 200, `{"windows":[],"exceptions":[],"settings":{}}`)
	s := newTestServer(t, reg, gw, nil)

	for _, c := range []struct {
		name, body string
		post, page func(http.ResponseWriter, *http.Request)
	}{
		{"access token", "name=n", s.handleTokenCreate, s.handleTokenList},
		{"access token, back to the profile", "name=n&back=/profile?tab=tokens", s.handleTokenCreate, s.handleProfile},
		{"calendar feed, create", "", s.handleScheduleFeedTokenCreate, s.handleSchedule},
		{"calendar feed, rotate", "", s.handleScheduleFeedTokenRotate, s.handleSchedule},
	} {
		t.Run(c.name, func(t *testing.T) {
			sess := testSession()
			serve := func(h func(http.ResponseWriter, *http.Request), method, target, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
				r := ctxReqSession(method, target, body, sess)
				r.SetPathValue("slug", "alice")
				for _, ck := range cookies {
					r.AddCookie(ck)
				}
				rec := httptest.NewRecorder()
				h(rec, r)
				return rec
			}
			made := serve(c.post, http.MethodPost, "/x", c.body, nil)
			loc := made.Header().Get("Location")
			if strings.Contains(loc, secret) {
				t.Errorf("the token is in the address: %s", loc)
			}
			if loc == "" { // shown straight away, with no redirect
				if !strings.Contains(made.Body.String(), secret) {
					t.Error("the token is never shown")
				}
				return
			}
			first := serve(c.page, http.MethodGet, loc, "", made.Result().Cookies())
			if !strings.Contains(first.Body.String(), secret) {
				t.Errorf("the next page (code %d, %d bytes) does not show the token", first.Code, first.Body.Len())
			}
			if got := first.Header().Get("Cache-Control"); got != "no-store" {
				t.Errorf("Cache-Control = %q on the page showing the token, want no-store", got)
			}
			again := serve(c.page, http.MethodGet, loc, "", first.Result().Cookies())
			if strings.Contains(again.Body.String(), secret) {
				t.Error("the token is shown a second time")
			}
		})
	}
}

// A secret named in an address is not shown: only the session supplies one.
func TestNewToken_InAnAddressShowsNothing(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces/alice/tokens", 200, `{"tokens":[]}`)
	gw := newFake().on(http.MethodGet, "/v1/schedule/availability", 200, `{"windows":[],"exceptions":[],"settings":{}}`)
	s := newTestServer(t, reg, gw, nil)

	for _, c := range []struct {
		name, target string
		page         http.HandlerFunc
	}{
		{"token list", "/workspaces/alice/tokens?new_token=planted-value", s.handleTokenList},
		{"profile", "/profile?tab=pat&new_token=planted-value", s.handleProfile},
		{"schedule", "/schedule?tab=bookings&new_feed_url=planted-value", s.handleSchedule},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := ctxReqSession(http.MethodGet, c.target, "", testSession())
			r.SetPathValue("slug", "alice")
			rec := httptest.NewRecorder()
			c.page(rec, r)
			if rec.Code != http.StatusOK {
				t.Fatalf("code = %d, want 200", rec.Code)
			}
			if strings.Contains(rec.Body.String(), "planted-value") {
				t.Error("the page shows a value taken from its address")
			}
		})
	}
}
