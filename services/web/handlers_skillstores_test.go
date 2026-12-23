package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The packaged-stores fragment lists bound stores and offers the owner's other stores as
// a NAME picker (already-bound excluded), no UUID shown.
func TestSkillStoresFragment_RendersBoundAndPicker(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/skills/sk1/stores", http.StatusOK, `{"stores":[
		{"binding_id":"b1","store_id":"s1","name":"Blueprints","backend":"native","item_count":2}
	]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[
		{"store_id":"s1","name":"Blueprints","backend":"native"},
		{"store_id":"s2","name":"Market notes","backend":"native"},
		{"store_id":"s3","name":"Repo store","backend":"github-repo"}
	]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleSkillStoresFragment(rec, ctxReq(http.MethodGet, "/workspace/skills/sk1/stores", "", map[string]string{"slug": "alice", "id": "sk1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "Blueprints") || !strings.Contains(body, `value="b1"`) {
		t.Errorf("bound store + binding id missing: %s", body)
	}
	// the picker offers the OTHER unbound stores (including github-repo), not the bound one
	if !strings.Contains(body, "Market notes") || !strings.Contains(body, "Repo store") {
		t.Errorf("picker should offer the unbound stores: %s", body)
	}
	if strings.Contains(body, ">s2<") {
		t.Errorf("store UUID must never be shown as visible text")
	}
}

func TestSkillStoresBind_PostsSkillBinding(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/stores/s2/bindings", http.StatusOK, `{"status":"ok","binding_id":"b9"}`)
	reg.on(http.MethodGet, "/v1/skills/sk1/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleSkillStoresBind(rec, ctxReq(http.MethodPost, "/workspace/skills/sk1/stores/bind", "store_id=s2", map[string]string{"slug": "alice", "id": "sk1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	last := reg.lastTo(http.MethodPost, "/v1/stores/s2/bindings")
	if last == nil {
		t.Fatal("bind POST not sent to the store's bindings endpoint")
	}
	for _, want := range []string{`"context_kind":"skill"`, `"context_id":"sk1"`, `"grain":"store"`} {
		if !strings.Contains(string(last.body), want) {
			t.Errorf("bind body missing %q: %s", want, last.body)
		}
	}
}

func TestSkillStoresBind_NoStorePickedShowsError(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/skills/sk1/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleSkillStoresBind(rec, ctxReq(http.MethodPost, "/workspace/skills/sk1/stores/bind", "store_id=", map[string]string{"slug": "alice", "id": "sk1"}))
	if !strings.Contains(rec.Body.String(), "Pick a store") {
		t.Errorf("expected a pick-a-store error: %s", rec.Body.String())
	}
}

func TestSkillStoresUnbind_DeletesBinding(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodDelete, "/v1/bindings/b1", http.StatusOK, `{"status":"ok"}`)
	reg.on(http.MethodGet, "/v1/skills/sk1/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleSkillStoresUnbind(rec, ctxReq(http.MethodPost, "/workspace/skills/sk1/stores/unbind", "binding_id=b1", map[string]string{"slug": "alice", "id": "sk1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	if reg.lastTo(http.MethodDelete, "/v1/bindings/b1") == nil {
		t.Fatal("unbind did not DELETE the binding")
	}
}
