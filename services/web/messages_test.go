package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// shown is the message a browser would see after following rec's redirect.
func shown(t *testing.T, s *server, rec *httptest.ResponseRecorder, param string) string {
	t.Helper()
	location, _, _ := strings.Cut(rec.Header().Get("Location"), "#")
	r := httptest.NewRequest(http.MethodGet, location, nil)
	for _, c := range rec.Result().Cookies() {
		r.AddCookie(c)
	}
	return s.pageMessage(httptest.NewRecorder(), r, param)
}

func TestPageMessagesComeFromCodes(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	for query, want := range map[string]string{
		"notice=saved":               "Saved.",
		"notice=Any+words+at+all":    "",
		"notice=%3Cb%3Ehi%3C%2Fb%3E": "",
		"notice=detail":              "",
	} {
		r := httptest.NewRequest(http.MethodGet, "/x?"+query, nil)
		if got := s.pageMessage(httptest.NewRecorder(), r, "notice"); got != want {
			t.Errorf("%s: message = %q, want %q", query, got, want)
		}
	}
}

func TestConsentPageShowsOnlyKnownMessages(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := run(t, s.handleConsent, ctxReq(http.MethodGet, "/consent?flash=Words+from+the+address", "", nil))
	if strings.Contains(rec.Body.String(), "Words from the address") {
		t.Error("the page shows text taken from the address")
	}
}

func TestRunTimeMessageTravelsOutsideTheAddress(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	loc := s.messageURL(rec, r, "/bookings/b1#top", "error", "that slot is taken")
	if loc != "/bookings/b1?error=detail#top" {
		t.Fatalf("location = %q", loc)
	}
	rec.Header().Set("Location", loc)
	if got := shown(t, s, rec, "error"); got != "that slot is taken" {
		t.Errorf("message = %q", got)
	}
}

func TestResponsesCarryAContentSecurityPolicy(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handler(s.routes("../../docs")).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	policy := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "object-src 'none'", "frame-ancestors 'none'"} {
		if !strings.Contains(policy, want) {
			t.Errorf("policy %q lacks %q", policy, want)
		}
	}
	if strings.Contains(policy, "unsafe-eval") {
		t.Errorf("policy %q allows eval", policy)
	}
}
