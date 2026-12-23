package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// handleNominations renders the partner queue and the agent queue (ADR-0109) as
// two sibling sections on one page.
func TestHandleNominations_bothSections(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/nominations", http.StatusOK,
		`[{"nomination_id":"pn1","associate_username":"bob","nominated_by_username":"alice","rationale":"good fit","status":"pending"}]`)
	reg.on(http.MethodGet, "/v1/ownership-transfers", http.StatusOK,
		`[{"nomination_id":"an1","agent_name":"helper-bot","is_template":true,"nominated_by_username":"alice","rationale":"shared","status":"pending"}]`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleNominations(rec, ctxReq(http.MethodGet, "/nominations", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Partner nominations", "bob", // partner section + row
		"Agent nominations", "helper-bot", "Per-partner template", // agent section + row + kind
		`/agents/alice/helper-bot?from=nominations`, // "try the agent" link (admin evaluates before approving)
		`/agent-nominations/an1/approve`,            // agent approve action
		`/nominations/pn1/approve`,                  // partner approve action
	} {
		if !strings.Contains(body, want) {
			t.Errorf("nominations page missing %q", want)
		}
	}
}

// A caller without agent:manage_collective sees the agent section's forbidden note.
func TestHandleNominations_agentForbidden(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/nominations", http.StatusOK, `[]`)
	reg.on(http.MethodGet, "/v1/ownership-transfers", http.StatusForbidden, `{"reason":"denied"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleNominations(rec, ctxReq(http.MethodGet, "/nominations", "", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Only a collective admin can review agent nominations.") {
		t.Error("expected the agent-section forbidden note")
	}
}

// handleAgentNominate maps the kind radio to is_template and posts to the agent.
func TestHandleAgentNominate(t *testing.T) {
	idPath := map[string]string{"id": "a1"}

	t.Run("template kind → is_template true + 303 back to the agent", func(t *testing.T) {
		reg := newFake() // default 200 {}
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominate(rec, ctxReq(http.MethodPost, "/x", "kind=template&rationale=mine", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		if got := rec.Header().Get("Location"); got != "/workspace/agents/a1" {
			t.Errorf("redirect = %q", got)
		}
		last := reg.lastTo(http.MethodPost, "/v1/agents/a1/ownership-transfers")
		if last == nil {
			t.Fatal("expected a registry POST to the nominate endpoint")
		}
		if !strings.Contains(string(last.body), `"is_template":true`) {
			t.Errorf("nominate body = %s, want is_template true", last.body)
		}
	})

	t.Run("singleton kind → is_template false", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominate(rec, ctxReq(http.MethodPost, "/x", "kind=singleton", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		last := reg.lastTo(http.MethodPost, "/v1/agents/a1/ownership-transfers")
		if last == nil || !strings.Contains(string(last.body), `"is_template":false`) {
			t.Errorf("expected is_template false, got %v", last)
		}
	})

	t.Run("registry rejects → status + reason surfaced", func(t *testing.T) {
		reg := newFake()
		reg.on(http.MethodPost, "/v1/agents/a1/ownership-transfers", http.StatusConflict,
			`{"reason":"this agent already has a pending nomination"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominate(rec, ctxReq(http.MethodPost, "/x", "kind=singleton", idPath))
		if rec.Code != http.StatusConflict {
			t.Fatalf("code=%d, want 409", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "already has a pending nomination") {
			t.Errorf("body = %q, want the registry reason", rec.Body.String())
		}
	})

	// The exposure confirmation (#257) rides the nominate body as confirm_expose.
	t.Run("confirm checkbox checked → confirm_expose true", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominate(rec, ctxReq(http.MethodPost, "/x", "kind=singleton&confirm_expose=true", idPath))
		last := reg.lastTo(http.MethodPost, "/v1/agents/a1/ownership-transfers")
		if last == nil || !strings.Contains(string(last.body), `"confirm_expose":true`) {
			t.Errorf("expected confirm_expose true, got %v", last)
		}
	})

	t.Run("confirm checkbox absent → confirm_expose false", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominate(rec, ctxReq(http.MethodPost, "/x", "kind=singleton", idPath))
		last := reg.lastTo(http.MethodPost, "/v1/agents/a1/ownership-transfers")
		if last == nil || !strings.Contains(string(last.body), `"confirm_expose":false`) {
			t.Errorf("expected confirm_expose false, got %v", last)
		}
	})
}

// Approve / decline proxy to the agent-nomination queue and bounce to /nominations.
func TestHandleAgentNominationResolve(t *testing.T) {
	idPath := map[string]string{"id": "n1"}

	t.Run("approve proxies + redirects", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominationApprove(rec, ctxReq(http.MethodPost, "/x", "", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		if reg.lastTo(http.MethodPost, "/v1/ownership-transfers/n1/approve") == nil {
			t.Error("expected a registry POST to the approve endpoint")
		}
		if got := rec.Header().Get("Location"); got != "/nominations" {
			t.Errorf("redirect = %q", got)
		}
	})

	t.Run("decline proxies + redirects", func(t *testing.T) {
		reg := newFake()
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleAgentNominationDecline(rec, ctxReq(http.MethodPost, "/x", "", idPath))
		if rec.Code != http.StatusSeeOther {
			t.Fatalf("code=%d, want 303", rec.Code)
		}
		if reg.lastTo(http.MethodPost, "/v1/ownership-transfers/n1/decline") == nil {
			t.Error("expected a registry POST to the decline endpoint")
		}
	})
}

// handleNominate (nominate an Associate from the Network page) proxies to the
// registry and redirects back to /network with a notice.
func TestHandleNominate_proxiesAndRedirects(t *testing.T) {
	reg := newFake().on(http.MethodPost, "/v1/workspaces/alice/nominations", http.StatusOK, `{}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleNominate(rec, ctxReq(http.MethodPost, "/network/nominate", "username=bob&rationale=great+work", nil))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	if got := rec.Header().Get("Location"); !strings.Contains(got, "/network") {
		t.Errorf("redirect = %q, want /network…", got)
	}
	if reg.lastTo(http.MethodPost, "/v1/workspaces/alice/nominations") == nil {
		t.Error("expected POST to /v1/workspaces/alice/nominations")
	}
}
