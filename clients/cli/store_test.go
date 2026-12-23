package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// storeTestServer wires a fake registry that echoes a canned JSON body, sets
// REGISTRY_URL + COLLECTIVE_CONFIG_DIR, and saves a JWT, so the cmdStore* funcs
// run end-to-end without a live stack. capturedReq holds the last request for
// path/method assertions.
type capturedReq struct {
	method string
	path   string
	ctype  string
}

func storeTestServer(t *testing.T, response string, cap *capturedReq) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if cap != nil {
			cap.method = r.Method
			cap.path = r.URL.Path
			cap.ctype = r.Header.Get("Content-Type")
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(response))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{
		"partner_id":         "p-1",
		"collective_id":      "c0",
		"preferred_username": "alice",
	})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
}

func TestCmdStore_Dispatch(t *testing.T) {
	storeTestServer(t, `{}`, nil)
	if err := cmdStore(nil); err == nil {
		t.Error("expected error for missing subcommand")
	}
	if err := cmdStore([]string{"frobnicate"}); err == nil {
		t.Error("expected error for unknown subcommand")
	}
}

func TestCmdStore_TableDriven(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		response   string
		wantErr    bool
		wantMethod string
		wantPath   string
	}{
		{"list", []string{"list"}, `{"stores":[]}`, false, http.MethodGet, "/v1/workspaces/alice/stores"},
		{"create native", []string{"create", "-name", "Store A"}, `{"status":"ok","store_id":"s1"}`, false, http.MethodPost, "/v1/workspaces/alice/stores"},
		{"create missing name", []string{"create"}, `{}`, true, "", ""},
		{"create github needs repo", []string{"create", "-name", "x", "-backend", "github-repo"}, `{}`, true, "", ""},
		{"create s3 needs integration", []string{"create", "-name", "x", "-backend", "s3"}, `{}`, true, "", ""},
		{"create s3 happy", []string{"create", "-name", "x", "-backend", "s3", "-integration", "int-7", "-bucket", "b", "-prefix", "p"}, `{"status":"ok","store_id":"s9","backend":"s3"}`, false, http.MethodPost, "/v1/workspaces/alice/stores"},
		{"rename", []string{"rename", "-store", "s1", "-name", "B"}, `{"status":"ok"}`, false, http.MethodPatch, "/v1/stores/s1"},
		{"rename missing", []string{"rename", "-store", "s1"}, `{}`, true, "", ""},
		{"delete", []string{"delete", "-store", "s1"}, `{"status":"ok"}`, false, http.MethodDelete, "/v1/stores/s1"},
		{"items", []string{"items", "-store", "s1"}, `{"items":[]}`, false, http.MethodGet, "/v1/stores/s1/items"},
		{"items missing", []string{"items"}, `{}`, true, "", ""},
		{"link", []string{"link", "-store", "s1", "-url", "https://e.x"}, `{"status":"ok","item_id":"i1"}`, false, http.MethodPost, "/v1/stores/s1/items"},
		{"link missing url", []string{"link", "-store", "s1"}, `{}`, true, "", ""},
		{"item-delete", []string{"item-delete", "-item", "i1"}, `{"status":"ok","removed_references":1}`, false, http.MethodDelete, "/v1/items/i1"},
		{"bind store-grain", []string{"bind", "-store", "s1", "-context-kind", "collaboration", "-context-id", "ask-1"}, `{"status":"ok","binding_id":"b1"}`, false, http.MethodPost, "/v1/stores/s1/bindings"},
		{"bind missing context", []string{"bind", "-store", "s1"}, `{}`, true, "", ""},
		// -agent resolves a name -> id then binds context_kind=agent. The fake server
		// echoes the agents list for BOTH the resolve and the bind; the last request
		// captured is the bind POST to /bindings (the agent named "Advisor" is found).
		{"bind to agent by name", []string{"bind", "-store", "s1", "-agent", "Advisor"}, `{"agents":[{"agent_id":"a-1","name":"Advisor"}]}`, false, http.MethodPost, "/v1/stores/s1/bindings"},
		{"bind agent not found", []string{"bind", "-store", "s1", "-agent", "Nobody"}, `{"agents":[{"agent_id":"a-1","name":"Advisor"}]}`, true, "", ""},
		{"bind agent + context is an error", []string{"bind", "-store", "s1", "-agent", "Advisor", "-context-kind", "project", "-context-id", "p1"}, `{}`, true, "", ""},
		{"bind agent + item is an error", []string{"bind", "-store", "s1", "-agent", "Advisor", "-item", "i1"}, `{"agents":[{"agent_id":"a-1","name":"Advisor"}]}`, true, "", ""},
		{"unbind", []string{"unbind", "-binding", "b1"}, `{"status":"ok"}`, false, http.MethodDelete, "/v1/bindings/b1"},
		{"unbind missing", []string{"unbind"}, `{}`, true, "", ""},
		{"bindings", []string{"bindings", "-store", "s1"}, `{"bindings":[]}`, false, http.MethodGet, "/v1/stores/s1/bindings"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var cap capturedReq
			storeTestServer(t, tt.response, &cap)
			err := cmdStore(tt.args)
			if tt.wantErr && err == nil {
				t.Fatalf("expected error")
			}
			if !tt.wantErr && err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !tt.wantErr {
				if cap.method != tt.wantMethod {
					t.Errorf("method = %s, want %s", cap.method, tt.wantMethod)
				}
				if cap.path != tt.wantPath {
					t.Errorf("path = %s, want %s", cap.path, tt.wantPath)
				}
			}
		})
	}
}

func TestCmdStoreUpload_Multipart(t *testing.T) {
	var cap capturedReq
	storeTestServer(t, `{"status":"ok","item_id":"i1"}`, &cap)
	dir := t.TempDir()
	fpath := filepath.Join(dir, "blueprint.txt")
	if err := os.WriteFile(fpath, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := cmdStore([]string{"upload", "-store", "s1", "-file", fpath, "-title", "Blueprint"}); err != nil {
		t.Fatalf("upload: %v", err)
	}
	if cap.method != http.MethodPost || cap.path != "/v1/stores/s1/items" {
		t.Errorf("upload went to %s %s", cap.method, cap.path)
	}
	if !strings.HasPrefix(cap.ctype, "multipart/form-data") {
		t.Errorf("upload must be multipart, got %q", cap.ctype)
	}
}

func TestCmdStoreUpload_MissingFile(t *testing.T) {
	storeTestServer(t, `{}`, nil)
	if err := cmdStore([]string{"upload", "-store", "s1"}); err == nil {
		t.Error("expected error when -file omitted")
	}
	if err := cmdStore([]string{"upload", "-store", "s1", "-file", "/nonexistent/x.txt"}); err == nil {
		t.Error("expected error for missing file on disk")
	}
}

func TestCmdStoreCreate_S3Body(t *testing.T) {
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		got = string(b)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","store_id":"s9"}`))
	}))
	t.Cleanup(srv.Close)
	t.Setenv("REGISTRY_URL", srv.URL)
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := saveToken(makeJWT(t, map[string]any{"partner_id": "p-1", "collective_id": "c0", "preferred_username": "alice"})); err != nil {
		t.Fatalf("saveToken: %v", err)
	}
	if err := cmdStore([]string{"create", "-name", "Store", "-backend", "s3", "-integration", "int-7", "-bucket", "my-bucket", "-prefix", "2026/plans"}); err != nil {
		t.Fatalf("create s3: %v", err)
	}
	for _, want := range []string{`"backend":"s3"`, `"partner_integration_id":"int-7"`, `"repo":"my-bucket/2026/plans"`} {
		if !strings.Contains(got, want) {
			t.Errorf("s3 create body missing %q: %s", want, got)
		}
	}
}

func TestS3Container_CLI(t *testing.T) {
	if got := s3Container("b", ""); got != "b" {
		t.Errorf("bucket only = %q", got)
	}
	if got := s3Container("b", "p/q"); got != "b/p/q" {
		t.Errorf("bucket+prefix = %q", got)
	}
	if got := s3Container("", "p"); got != "" {
		t.Errorf("no bucket must be empty, got %q", got)
	}
}

func TestCmdStore_RequiresToken(t *testing.T) {
	t.Setenv("COLLECTIVE_CONFIG_DIR", t.TempDir())
	if err := cmdStore([]string{"list"}); err == nil {
		t.Error("expected error when not logged in")
	}
}
