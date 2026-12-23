package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// stubWelcomeReg returns a fakeCaller with the registry stubs needed by
// welcomePage. hasWorkspace controls whether the partner has a workspace
// (and thus Progress ≥ 1).
func stubWelcomeReg(track string, jokeAllowed bool, hasWorkspace bool) *fakeCaller {
	accessBody := `{"access":{"allowed":false,"level":"denied","reason":"open/denied policy"}}`
	if jokeAllowed {
		accessBody = `{"access":{"allowed":true,"level":"full","reason":"open/full policy"}}`
	}
	trackBody := `{"onboarding_track":null}`
	if track != "" {
		trackBody = `{"onboarding_track":"` + track + `"}`
	}
	wsBody := `{"reason":"not found"}`
	wsStatus := http.StatusNotFound
	if hasWorkspace {
		wsBody = `{"workspace_id":"ws1"}`
		wsStatus = http.StatusOK
	}
	// The FR56 demo resolves tell-me-a-joke by name (collective template) before
	// checking access — the registry list answers the ?q= lookup (#222).
	jokeList := `[{"agent_id":"joke-tpl","name":"tell-me-a-joke","owner_scope":"collective","is_template":true,"description":"jokes"}]`
	return newFake().
		on(http.MethodGet, "/v1/workspaces/alice", wsStatus, wsBody).
		on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[]}`).
		on(http.MethodGet, "/v1/partners/alice/marketplace.json", http.StatusOK, `{"plugins":[]}`).
		on(http.MethodGet, "/v1/partners/alice/onboarding", http.StatusOK, trackBody).
		on(http.MethodGet, "/v1/agents", http.StatusOK, jokeList).
		on(http.MethodGet, "/v1/agents/joke-tpl/access", http.StatusOK, accessBody)
}

func TestWelcomePage_TrackNotSet_ShowsTrackQuestion(t *testing.T) {
	srv := newTestServer(t, stubWelcomeReg("", false, false), nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcome(w, ctxReq(http.MethodGet, "/welcome", "", nil))
	body := w.Body.String()
	if !strings.Contains(body, "Quick question") {
		t.Errorf("expected track-selection question, got:\n%s", body)
	}
	if !strings.Contains(body, `value="technical"`) {
		t.Errorf("expected technical button, got:\n%s", body)
	}
}

func TestWelcomePage_TechnicalTrack_ShowsCLICopy(t *testing.T) {
	srv := newTestServer(t, stubWelcomeReg("technical", true, false), nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcome(w, ctxReq(http.MethodGet, "/welcome", "", nil))
	body := w.Body.String()
	if strings.Contains(body, "Quick question") {
		t.Error("track already set — should not show track-selection form")
	}
	if !strings.Contains(body, "Technical track") {
		t.Errorf("expected technical-track label, got:\n%s", body)
	}
}

func TestWelcomePage_NonTechnicalTrack(t *testing.T) {
	srv := newTestServer(t, stubWelcomeReg("non-technical", true, false), nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcome(w, ctxReq(http.MethodGet, "/welcome", "", nil))
	body := w.Body.String()
	if !strings.Contains(body, "Non-technical track") {
		t.Errorf("expected non-technical-track label, got:\n%s", body)
	}
}

func TestWelcomePage_AILiteracy_OpenAtLevelZero(t *testing.T) {
	srv := newTestServer(t, stubWelcomeReg("", false, false), nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcome(w, ctxReq(http.MethodGet, "/welcome", "", nil))
	body := w.Body.String()
	// Progress=0 → details element must have the "open" attribute.
	if !strings.Contains(body, "<details open>") {
		t.Errorf("AI literacy section should be expanded at level 0, got:\n%s", body)
	}
}

func TestWelcomePage_AILiteracy_CollapsedAfterLevel0(t *testing.T) {
	// workspace exists → progress ≥ 1 → details should not be open
	reg := stubWelcomeReg("technical", true, true)
	srv := newTestServer(t, reg, nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcome(w, ctxReq(http.MethodGet, "/welcome", "", nil))
	body := w.Body.String()
	if strings.Contains(body, "<details open>") {
		t.Error("AI literacy section should be collapsed at progress > 0")
	}
}

func TestWelcomePage_PermissionDemo_JokeAccessible(t *testing.T) {
	srv := newTestServer(t, stubWelcomeReg("technical", true, false), nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcome(w, ctxReq(http.MethodGet, "/welcome", "", nil))
	body := w.Body.String()
	if !strings.Contains(body, "tell-me-a-joke") {
		t.Errorf("expected permission demo to mention tell-me-a-joke, got:\n%s", body)
	}
	if !strings.Contains(body, "[private agent]") {
		t.Errorf("expected permission demo to mention private agent, got:\n%s", body)
	}
}

func TestHandleWelcomeTrack_SavesTechnical(t *testing.T) {
	reg := stubWelcomeReg("", false, false)
	reg.on(http.MethodPatch, "/v1/partners/alice/onboarding", http.StatusOK, `{"status":"ok"}`)
	srv := newTestServer(t, reg, nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcomeTrack(w, ctxReq(http.MethodPost, "/welcome/track", "track=technical", nil))
	if w.Code != http.StatusSeeOther {
		t.Errorf("expected 303 redirect, got %d", w.Code)
	}
	if got := w.Header().Get("Location"); got != "/welcome" {
		t.Errorf("expected redirect to /welcome, got %q", got)
	}
	call := reg.lastTo(http.MethodPatch, "/v1/partners/alice/onboarding")
	if call == nil {
		t.Fatal("expected PATCH /v1/partners/alice/onboarding to have been called")
	}
	if !strings.Contains(string(call.body), "technical") {
		t.Errorf("expected body to contain 'technical', got %s", call.body)
	}
}

func TestHandleWelcomeTrack_InvalidTrack_SkipsRegistry(t *testing.T) {
	reg := stubWelcomeReg("", false, false)
	srv := newTestServer(t, reg, nil, nil)
	w := httptest.NewRecorder()
	srv.handleWelcomeTrack(w, ctxReq(http.MethodPost, "/welcome/track", "track=hacker", nil))
	if w.Code != http.StatusSeeOther {
		t.Errorf("expected 303 redirect, got %d", w.Code)
	}
	if call := reg.lastTo(http.MethodPatch, "/v1/partners/alice/onboarding"); call != nil {
		t.Error("registry PATCH should not be called for invalid track value")
	}
}
