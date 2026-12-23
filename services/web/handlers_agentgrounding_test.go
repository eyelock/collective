package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The runtime stores fragment lists bound stores and offers the owner's other stores as
// a NAME picker (only already-bound excluded — every backend is bindable at the runtime
// grain, ADR-0085), no UUID shown.
func TestAgentGroundingFragment_RendersBoundAndPicker(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/agents/a1/stores", http.StatusOK, `{"stores":[
		{"binding_id":"b1","store_id":"s1","name":"Blueprints","backend":"native","item_count":2}
	]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[
		{"store_id":"s1","name":"Blueprints","backend":"native"},
		{"store_id":"s2","name":"Market notes","backend":"native"},
		{"store_id":"s3","name":"Repo store","backend":"github-repo"}
	]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentGroundingFragment(rec, ctxReq(http.MethodGet, "/workspace/agents/a1/grounding", "", map[string]string{"slug": "alice", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	// the bound store + its unbind affordance
	if !strings.Contains(body, "Blueprints") || !strings.Contains(body, `value="b1"`) {
		t.Errorf("bound store + binding id missing: %s", body)
	}
	// the picker offers the OTHER unbound stores — including github-repo (runtime grain),
	// but not the already-bound one.
	if !strings.Contains(body, "Market notes") {
		t.Errorf("picker should offer the unbound native store")
	}
	if !strings.Contains(body, "Repo store") {
		t.Errorf("github-repo store should be offered at the runtime grain")
	}
	if strings.Contains(body, ">s2<") {
		t.Errorf("store UUID must never be shown as visible text")
	}
}

func TestAgentGroundingBind_PostsAgentBinding(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/stores/s2/bindings", http.StatusOK, `{"status":"ok","binding_id":"b9"}`)
	reg.on(http.MethodGet, "/v1/agents/a1/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentGroundingBind(rec, ctxReq(http.MethodPost, "/workspace/agents/a1/grounding/bind", "store_id=s2", map[string]string{"slug": "alice", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	last := reg.lastTo(http.MethodPost, "/v1/stores/s2/bindings")
	if last == nil {
		t.Fatal("bind POST not sent to the store's bindings endpoint")
	}
	for _, want := range []string{`"context_kind":"agent"`, `"context_id":"a1"`, `"grain":"store"`} {
		if !strings.Contains(string(last.body), want) {
			t.Errorf("bind body missing %q: %s", want, last.body)
		}
	}
}

func TestAgentGroundingBind_NoStorePickedShowsError(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/agents/a1/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentGroundingBind(rec, ctxReq(http.MethodPost, "/workspace/agents/a1/grounding/bind", "store_id=", map[string]string{"slug": "alice", "id": "a1"}))
	if !strings.Contains(rec.Body.String(), "Pick a store") {
		t.Errorf("expected a pick-a-store error: %s", rec.Body.String())
	}
}

func TestAgentGroundingUnbind_DeletesBinding(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodDelete, "/v1/bindings/b1", http.StatusOK, `{"status":"ok"}`)
	reg.on(http.MethodGet, "/v1/agents/a1/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentGroundingUnbind(rec, ctxReq(http.MethodPost, "/workspace/agents/a1/grounding/unbind", "binding_id=b1", map[string]string{"slug": "alice", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if reg.lastTo(http.MethodDelete, "/v1/bindings/b1") == nil {
		t.Fatal("unbind did not DELETE the binding")
	}
}

// The store detail page surfaces which agents a store grounds, by NAME.
func TestStoreDetail_ShowsAgentGroundingBindings(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK,
		`{"stores":[{"store_id":"s1","name":"Store A","backend":"native"}]}`)
	reg.on(http.MethodGet, "/v1/stores/s1/items", http.StatusOK, `{"items":[]}`)
	reg.on(http.MethodGet, "/v1/stores/s1/bindings", http.StatusOK, `{"bindings":[
		{"binding_id":"b1","store_id":"s1","grain":"store","context_kind":"agent","context_id":"a1"},
		{"binding_id":"b2","store_id":"s1","grain":"store","context_kind":"project","context_id":"p1"}
	]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/agents", http.StatusOK,
		`{"agents":[{"agent_id":"a1","name":"Property Advisor"}]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleStoreDetail(rec, ctxReq(http.MethodGet, "/workspaces/alice/stores/s1", "", map[string]string{"slug": "alice", "id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Property Advisor") {
		t.Errorf("store detail should name the grounded agent: %s", body)
	}
	// the project binding is NOT an agent grounding — must not appear in this section
	if strings.Contains(body, "p1") {
		t.Errorf("project binding leaked into the grounding section")
	}
}
