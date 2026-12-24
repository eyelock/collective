package main

import (
	"errors"
	"net/http"
	"strings"
	"testing"
)

func TestHandleProfile_ConciergeTab(t *testing.T) {
	reg := newFake().
		on("GET", "/v1/partners/alice/profile", 200, `{"partner_id":"p","username":"alice"}`).
		on("GET", "/v1/me/concierge-settings", 200,
			`{"system_prompt":"Be terse.","context_cache_ttl_seconds":120,"bio":"hi","effective_primer":"Be terse."}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleProfile, ctxReq(http.MethodGet, "/profile", "", nil))
	if rec.Code != 200 {
		t.Fatalf("code = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Be terse.") {
		t.Error("Concierge tab should show the saved custom system prompt")
	}
	if !strings.Contains(body, `value="120"`) {
		t.Error("Concierge tab should show the saved TTL")
	}
	if !strings.Contains(body, "profile-tab-concierge") {
		t.Error("profile page should have a Concierge tab button")
	}
}

func TestHandleConciergeSettingsUpdate(t *testing.T) {
	s := newTestServer(t, nil, nil, nil) // default fake → 200
	rec := run(t, s.handleConciergeSettingsUpdate,
		ctxReq(http.MethodPost, "/profile/concierge-settings",
			"system_prompt=Be+terse.&context_cache_ttl_seconds=120", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	got := newFakeLast(s, http.MethodPut, "/v1/me/concierge-settings")
	if got == nil {
		t.Fatal("should PUT to /v1/me/concierge-settings")
	}
	if !strings.Contains(string(got.body), `"Be terse."`) || !strings.Contains(string(got.body), `"context_cache_ttl_seconds":120`) {
		t.Errorf("body missing system_prompt/ttl: %s", got.body)
	}
}

func TestHandleConciergeSettingsUpdate_InvalidTTLDefaultsTo600(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := run(t, s.handleConciergeSettingsUpdate,
		ctxReq(http.MethodPost, "/profile/concierge-settings",
			"system_prompt=x&context_cache_ttl_seconds=not-a-number", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	got := newFakeLast(s, http.MethodPut, "/v1/me/concierge-settings")
	if got == nil || !strings.Contains(string(got.body), `"context_cache_ttl_seconds":600`) {
		t.Errorf("an invalid ttl should default to 600, got: %s", got.body)
	}
}

func TestHandleConciergeSettingsUpdate_RegistryUnreachable(t *testing.T) {
	reg := newFake().onErr("PUT", "/v1/me/concierge-settings", errors.New("registry down"))
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleConciergeSettingsUpdate,
		ctxReq(http.MethodPost, "/profile/concierge-settings", "system_prompt=x", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303 (a registry outage still redirects, with a failure notice)", rec.Code)
	}
	loc := rec.Header().Get("Location")
	if !strings.Contains(loc, "notice=save_failed") {
		t.Errorf("redirect should carry a failure notice, got %q", loc)
	}
}

func TestHandleConciergeSettingsUpdate_NonOKStatus(t *testing.T) {
	reg := newFake().on("PUT", "/v1/me/concierge-settings", 403, `{"error":"denied"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := run(t, s.handleConciergeSettingsUpdate,
		ctxReq(http.MethodPost, "/profile/concierge-settings", "system_prompt=x", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("code = %d, want the upstream's 403 passed through", rec.Code)
	}
}

func TestHandleImproveConciergePromptWeb(t *testing.T) {
	t.Run("renders unranked candidates", func(t *testing.T) {
		gw := newFake().on("POST", "/v1/me/concierge-settings/improve", 200,
			`{"candidates":["candidate one","candidate two"]}`)
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handleImproveConciergePromptWeb,
			ctxReq(http.MethodPost, "/profile/concierge-settings/improve", "", nil))
		if rec.Code != 200 {
			t.Fatalf("code = %d", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "candidate one") || !strings.Contains(body, "candidate two") {
			t.Errorf("fragment should render both candidates, got: %s", body)
		}
	})

	t.Run("upstream error surfaces as a fragment error, not a 500", func(t *testing.T) {
		gw := newFake().on("POST", "/v1/me/concierge-settings/improve", 400,
			`{"error":"set a bio on your Profile tab first"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handleImproveConciergePromptWeb,
			ctxReq(http.MethodPost, "/profile/concierge-settings/improve", "", nil))
		if rec.Code != 200 {
			t.Fatalf("fragment response itself should be 200, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "alert-destructive") {
			t.Error("a failed upstream call should render the error alert fragment")
		}
	})

	t.Run("gateway unreachable also renders the error fragment", func(t *testing.T) {
		gw := newFake().onErr("POST", "/v1/me/concierge-settings/improve", errors.New("connection refused"))
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handleImproveConciergePromptWeb,
			ctxReq(http.MethodPost, "/profile/concierge-settings/improve", "", nil))
		if rec.Code != 200 {
			t.Fatalf("fragment response itself should be 200, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Couldn&#39;t reach the Concierge improve engine.") {
			t.Errorf("a network error should render the unreachable-engine message, got: %s", rec.Body.String())
		}
	})

	t.Run("upstream 5xx also renders the error fragment", func(t *testing.T) {
		gw := newFake().on("POST", "/v1/me/concierge-settings/improve", 500, `{"error":"boom"}`)
		s := newTestServer(t, nil, gw, nil)
		rec := run(t, s.handleImproveConciergePromptWeb,
			ctxReq(http.MethodPost, "/profile/concierge-settings/improve", "", nil))
		if rec.Code != 200 {
			t.Fatalf("fragment response itself should be 200, got %d", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Couldn&#39;t reach the Concierge improve engine.") {
			t.Errorf("a 5xx should render the unreachable-engine message, got: %s", rec.Body.String())
		}
	})
}
