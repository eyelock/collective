package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// P1a: the agent-detail bundle fragment must surface the "Get this agent locally"
// install command for ANY agent — including a wizard-built, plugin-less one. The
// handler idempotently ensures the agent has a plugin (registry side) and then
// renders the ynh install command + PAT link + ZIP fallback.
func TestAgentBundleFragment_ShowsInstallForPluginlessAgent(t *testing.T) {
	reg := newFake().
		// Ensure succeeds: the registry created (or found) a plugin for the agent.
		on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusOK, `{"status":"ok","plugin_id":"pl-new"}`).
		// No co-bundled agents and a single workspace agent (this one).
		on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, `{"agents":[]}`).
		on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[{"id":"ag-1","name":"poet"}]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentBundleFragment(rec, ctxReq(http.MethodGet, "/workspace/agents/ag-1/bundle", "",
		map[string]string{"slug": "alice", "id": "ag-1"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// The install command must render even though the agent had no plugin.
	if !strings.Contains(body, "Get this agent locally") {
		t.Errorf("install block heading missing")
	}
	if !strings.Contains(body, `ynh install "/git/c-uuid/alice"`) {
		t.Errorf("ynh install command missing or wrong git URL; body:\n%s", body)
	}
	// PAT link + ZIP fallback present.
	if !strings.Contains(body, "/workspaces/alice/tokens") {
		t.Errorf("PAT management link missing")
	}
	if !strings.Contains(body, "?format=zip") {
		t.Errorf("ZIP fallback URL missing")
	}
	// The ensure step must actually have been attempted.
	if reg.lastTo(http.MethodPost, "/v1/agents/ag-1/plugin/ensure") == nil {
		t.Errorf("expected plugin ensure to be called")
	}
}

// When the ensure step fails (e.g. caller is not the owner), the install block is
// omitted gracefully — the fragment still renders the bundle management UI without
// erroring the page.
func TestAgentBundleFragment_OmitsInstallWhenEnsureFails(t *testing.T) {
	reg := newFake().
		on(http.MethodPost, "/v1/agents/ag-1/plugin/ensure", http.StatusForbidden, `{"status":"denied"}`).
		on(http.MethodGet, "/v1/agents/ag-1/bundle/members", http.StatusOK, `{"agents":[]}`).
		on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK, `{"agents":[{"id":"ag-1","name":"poet"}]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentBundleFragment(rec, ctxReq(http.MethodGet, "/workspace/agents/ag-1/bundle", "",
		map[string]string{"slug": "alice", "id": "ag-1"}))

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (never error the page), got %d", rec.Code)
	}
	body := rec.Body.String()
	if strings.Contains(body, "Get this agent locally") {
		t.Errorf("install block must be omitted when ensure fails")
	}
	// The Bundle management section still renders.
	if !strings.Contains(body, "Bundle") {
		t.Errorf("bundle management section should still render")
	}
}
