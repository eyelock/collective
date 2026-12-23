package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const onboardingHeading = "Here's how the collective works"

// The orientation card shows for anyone who hasn't dismissed it — it must
// persist across visits and agent-building (it previously vanished at the
// first agent, and its zero-agents read could fail silently and hide it from
// the exact person it was built for). With the empty default preferences store
// (fake returns {}), no dismissal is recorded, so the card shows.
func TestHandleHome_ShowsOnboardingUntilDismissed(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/", "", nil))

	body := rec.Body.String()
	if !strings.Contains(body, onboardingHeading) {
		t.Fatalf("onboarding card must show when no dismissal is stored")
	}
	for _, want := range []string{"Try an agent", "Build your first agent", "Add your bio", "Ask the Concierge", "Don't show this again"} {
		if !strings.Contains(body, want) {
			t.Errorf("onboarding card missing %q", want)
		}
	}
}

// A stored onboarding.dismissed=true preference (ADR-0080) hides the card —
// cross-device, no cookie involved.
func TestHandleHome_StoredDismissalHidesOnboarding(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/me/preferences",
		http.StatusOK, `{"preferences":{"onboarding.dismissed":true}}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleHome(rec, ctxReq(http.MethodGet, "/", "", nil))

	if strings.Contains(rec.Body.String(), onboardingHeading) {
		t.Errorf("onboarding card must stay hidden once dismissed in the store")
	}
}

// Legacy migration: the old per-browser cookie is honoured ONCE — its presence
// (with no stored key) writes the dismissal through to the store and hides the
// card. After that the store is the source of truth.
func TestHandleHome_LegacyCookieWritesThroughAndHides(t *testing.T) {
	reg := newFake() // GET preferences → {} (no stored key)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	req := ctxReq(http.MethodGet, "/", "", nil)
	req.AddCookie(&http.Cookie{Name: onboardDismissCookie, Value: "1"})
	s.handleHome(rec, req)

	if strings.Contains(rec.Body.String(), onboardingHeading) {
		t.Errorf("legacy cookie must hide the card on the migrating visit")
	}
	// The dismissal must have been written through to the store.
	if got := reg.lastTo(http.MethodPut, "/v1/me/preferences"); got == nil {
		t.Errorf("legacy cookie must write the dismissal through to the preferences store")
	} else if !strings.Contains(string(got.body), "onboarding.dismissed") {
		t.Errorf("write-through must target onboarding.dismissed, got %s", got.body)
	}
}

// Dismiss writes the cross-device preference, clears the legacy cookie, and
// redirects. No year-long cookie is set any more (the cookie is retired).
func TestHandleOnboardingDismiss_WritesPreferenceAndClearsCookie(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleOnboardingDismiss(rec, ctxReq(http.MethodPost, "/onboarding/dismiss", "", nil))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d", rec.Code)
	}
	got := reg.lastTo(http.MethodPut, "/v1/me/preferences")
	if got == nil || !strings.Contains(string(got.body), `"onboarding.dismissed":true`) {
		t.Errorf("dismiss must PUT onboarding.dismissed=true, got %v", got)
	}
	cookie := rec.Header().Get("Set-Cookie")
	if !strings.Contains(cookie, onboardDismissCookie+"=") || !strings.Contains(cookie, "Max-Age=0") {
		t.Errorf("dismiss must clear (retire) the legacy cookie, got %q", cookie)
	}
}

// Restore writes the preference back to false, clears the legacy cookie, and
// redirects — the control stays available on /profile.
func TestHandleOnboardingRestore_WritesFalseAndClearsCookie(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleOnboardingRestore(rec, ctxReq(http.MethodPost, "/onboarding/restore", "", nil))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d", rec.Code)
	}
	got := reg.lastTo(http.MethodPut, "/v1/me/preferences")
	if got == nil || !strings.Contains(string(got.body), `"onboarding.dismissed":false`) {
		t.Errorf("restore must PUT onboarding.dismissed=false, got %v", got)
	}
	cookie := rec.Header().Get("Set-Cookie")
	if !strings.Contains(cookie, "Max-Age=0") {
		t.Errorf("restore must clear the legacy cookie, got %q", cookie)
	}
}
