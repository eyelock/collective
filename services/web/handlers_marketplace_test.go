package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleSkillListToggle_List(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/sk-1/list-toggle", "listed=true", map[string]string{"slug": "ws1", "id": "sk-1"})
	w := httptest.NewRecorder()
	s.handleSkillListToggle(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	seen := reg.lastTo(http.MethodPost, "/v1/skills/sk-1/listing")
	if seen == nil {
		t.Fatal("expected a POST to /v1/skills/sk-1/listing")
	}
}

func TestHandleSkillListToggle_Unlist(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/sk-1/list-toggle", "listed=false", map[string]string{"slug": "ws1", "id": "sk-1"})
	w := httptest.NewRecorder()
	s.handleSkillListToggle(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if reg.lastTo(http.MethodDelete, "/v1/skills/sk-1/listing") == nil {
		t.Fatal("expected a DELETE of /v1/skills/sk-1/listing")
	}
}

func TestHandleMarketplaceBrowse_RendersSkillsAndPlugins(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/workspaces/ws1/marketplace/skills", http.StatusOK,
			`{"skills":[{"skill_id":"sk-2","name":"cool-skill","owner_username":"bob","workspace_slug":"bobs-ws","grade":"silver","shield_status":"clean","permission_card":["use the Bash tool"]}]}`).
		on(http.MethodGet, "/v1/workspaces/ws1/plugins", http.StatusOK,
			`{"plugins":[{"id":"pl-1","name":"my-plugin"}]}`)
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodGet, "/workspaces/ws1/marketplace", "", map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleMarketplaceBrowse(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "cool-skill") || !strings.Contains(w.Body.String(), "my-plugin") {
		t.Fatalf("expected rendered skill + plugin in body, got:\n%s", w.Body.String())
	}
}

func TestHandleMarketplaceBrowse_RegistryError(t *testing.T) {
	reg := newFake()
	reg.onErr(http.MethodGet, "/v1/workspaces/ws1/marketplace/skills", errMeterDown)
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodGet, "/workspaces/ws1/marketplace", "", map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleMarketplaceBrowse(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (page still renders with an error banner), got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Couldn&#39;t reach the marketplace") && !strings.Contains(w.Body.String(), "Couldn't reach the marketplace") {
		t.Fatalf("expected the error banner in body, got:\n%s", w.Body.String())
	}
}

func TestHandleMarketplaceInstallRequest_ForwardsDestPlugin(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/marketplace/skills/sk-2/install-requests",
		"dest_plugin_id=pl-1", map[string]string{"slug": "ws1", "id": "sk-2"})
	w := httptest.NewRecorder()
	s.handleMarketplaceInstallRequest(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	seen := reg.lastTo(http.MethodPost, "/v1/marketplace/skills/sk-2/install-requests")
	if seen == nil {
		t.Fatal("expected a call to create the install request")
	}
	if !strings.Contains(string(seen.body), `"dest_plugin_id":"pl-1"`) {
		t.Fatalf("expected dest_plugin_id in body, got %s", seen.body)
	}
}

func TestHandleMarketplaceRequests_GathersOnlyListedSkills(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/workspaces/ws1/skills", http.StatusOK,
			`{"skills":[{"id":"sk-1","name":"listed-skill","listed":true},{"id":"sk-2","name":"unlisted-skill","listed":false}]}`).
		on(http.MethodGet, "/v1/skills/sk-1/install-requests", http.StatusOK,
			`[{"request_id":"req-1","requester_username":"carol","created_at":"2026-07-01T00:00:00Z"}]`)
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodGet, "/workspaces/ws1/marketplace/requests", "", map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleMarketplaceRequests(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "listed-skill") || !strings.Contains(w.Body.String(), "carol") {
		t.Fatalf("expected the pending request rendered, got:\n%s", w.Body.String())
	}
	if reg.lastTo(http.MethodGet, "/v1/skills/sk-2/install-requests") != nil {
		t.Fatal("should not have queried install-requests for an unlisted skill")
	}
}

func TestHandleMarketplaceRequestApprove_Forwards(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/marketplace/requests/req-1/approve", "", map[string]string{"slug": "ws1", "id": "req-1"})
	w := httptest.NewRecorder()
	s.handleMarketplaceRequestApprove(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if reg.lastTo(http.MethodPost, "/v1/install-requests/req-1/approve") == nil {
		t.Fatal("expected a call to approve the request")
	}
}

func TestHandleMarketplaceRequestDecline_Forwards(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/marketplace/requests/req-1/decline", "", map[string]string{"slug": "ws1", "id": "req-1"})
	w := httptest.NewRecorder()
	s.handleMarketplaceRequestDecline(w, r)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected redirect, got %d", w.Code)
	}
	if reg.lastTo(http.MethodPost, "/v1/install-requests/req-1/decline") == nil {
		t.Fatal("expected a call to decline the request")
	}
}
