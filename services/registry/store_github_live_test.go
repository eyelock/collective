package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ghServer is a fake GitHub Contents API. It serves a directory listing at the
// repo root and a single base64-encoded file, so the live githubHTTPContents
// request-building + response-parsing paths run without reaching api.github.com.
func ghServer(t *testing.T) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The client must send the bearer + the github media type.
		if got := r.Header.Get("Authorization"); got != "Bearer tok-123" {
			t.Errorf("authorization header = %q, want Bearer tok-123", got)
		}
		if got := r.Header.Get("Accept"); got != "application/vnd.github+json" {
			t.Errorf("accept header = %q", got)
		}
		switch {
		case strings.HasSuffix(r.URL.Path, "/contents/"):
			// Directory listing (array).
			_ = json.NewEncoder(w).Encode([]ghContentsResp{
				{Path: "README.md", Name: "README.md", Type: "file", Size: 12},
				{Path: "docs", Name: "docs", Type: "dir"},
			})
		case strings.HasSuffix(r.URL.Path, "/contents/README.md"):
			// Single file (object, base64 content).
			_ = json.NewEncoder(w).Encode(ghContentsResp{
				Path: "README.md", Name: "README.md", Type: "file", Size: 12,
				Content: base64.StdEncoding.EncodeToString([]byte("hello store")) + "\n", Encoding: "base64",
			})
		case strings.HasSuffix(r.URL.Path, "/contents/missing.txt"):
			w.WriteHeader(http.StatusNotFound)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
}

func TestGithubHTTPContents_ListPath(t *testing.T) {
	srv := ghServer(t)
	defer srv.Close()
	c := newGithubHTTPContents(srv.URL, "tok-123", srv.Client())
	entries, err := c.ListPath(context.Background(), "octocat/hello", "")
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(entries) != 2 || entries[0].Name != "README.md" || entries[1].Type != "dir" {
		t.Fatalf("entries = %+v", entries)
	}
}

func TestGithubHTTPContents_ListPathOnFileIsNotADirectory(t *testing.T) {
	srv := ghServer(t)
	defer srv.Close()
	c := newGithubHTTPContents(srv.URL, "tok-123", srv.Client())
	// A single-file path returns an object, not an array → "not a directory".
	if _, err := c.ListPath(context.Background(), "octocat/hello", "README.md"); err == nil {
		t.Fatal("listing a file path must error (object, not array)")
	}
}

func TestGithubHTTPContents_GetFile(t *testing.T) {
	srv := ghServer(t)
	defer srv.Close()
	c := newGithubHTTPContents(srv.URL, "tok-123", srv.Client())
	raw, meta, err := c.GetFile(context.Background(), "octocat/hello", "README.md")
	if err != nil {
		t.Fatalf("get: %v", err)
	}
	if string(raw) != "hello store" {
		t.Fatalf("content = %q", raw)
	}
	if meta.Name != "README.md" || meta.Type != "file" {
		t.Fatalf("meta = %+v", meta)
	}
}

func TestGithubHTTPContents_GetFileNon200(t *testing.T) {
	srv := ghServer(t)
	defer srv.Close()
	c := newGithubHTTPContents(srv.URL, "tok-123", srv.Client())
	if _, _, err := c.GetFile(context.Background(), "octocat/hello", "missing.txt"); err == nil {
		t.Fatal("a 404 from GitHub must surface as an error")
	}
}

func TestNewGithubHTTPContents_Defaults(t *testing.T) {
	c := newGithubHTTPContents("", "", nil)
	if c.apiBase != "https://api.github.com" {
		t.Fatalf("apiBase default = %q", c.apiBase)
	}
	if c.client == nil {
		t.Fatal("client must default to http.DefaultClient")
	}
}

// --- registry helpers: list + stream a github-repo store end to end ----------

func githubStoreServer(t *testing.T, apiBase string) (*server, *fakeStoreStore) {
	t.Helper()
	st := &fakeStoreStore{
		storeByID: storeRow{ID: "s1", WorkspaceID: "w1", Backend: "github-repo", Repo: "octocat/hello"},
		ghToken:   "tok-123",
		ghRepo:    "octocat/hello",
	}
	return &server{
		logger:        discardLogger(),
		collectives:   fakeResolver{id: "c-uuid"},
		stores:        st,
		workspaces:    &fakeWorkspaceStore{isOwner: true},
		githubAPIBase: apiBase,
	}, st
}

func TestHandleListItems_GithubBackend(t *testing.T) {
	srv := ghServer(t)
	defer srv.Close()
	s, _ := githubStoreServer(t, srv.URL)
	rec := httptest.NewRecorder()
	s.handleListItems(rec, req(http.MethodGet, "/v1/stores/s1/items", "", map[string]string{"id": "s1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("github list = %d (%s)", rec.Code, rec.Body.String())
	}
	// GET /v1/stores/{id}/items is a bare array (ADR-0139); backend rides the
	// X-Store-Backend header, not the body.
	var items []storeItemRow
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatal(err)
	}
	if rec.Header().Get("X-Store-Backend") != "github-repo" || len(items) != 1 || items[0].Title != "README.md" {
		t.Fatalf("unexpected github listing: %s (X-Store-Backend=%q)", rec.Body.String(), rec.Header().Get("X-Store-Backend"))
	}
}

func TestHandleGetItemContent_GithubBackend(t *testing.T) {
	srv := ghServer(t)
	defer srv.Close()
	s, st := githubStoreServer(t, srv.URL)
	st.itemByID = storeItemRow{ID: "i1", StoreID: "s1", Kind: "file", BackendKey: "README.md"}
	st.itemStoreID = "s1"
	rec := httptest.NewRecorder()
	s.handleGetItemContent(rec, req(http.MethodGet, "/v1/items/i1/content", "", map[string]string{"id": "i1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("github content = %d (%s)", rec.Code, rec.Body.String())
	}
	if got, _ := io.ReadAll(rec.Body); string(got) != "hello store" {
		t.Fatalf("streamed content = %q", got)
	}
}
