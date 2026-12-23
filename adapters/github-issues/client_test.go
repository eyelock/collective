package githubissues

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/domain/contract"
)

func ghSrv(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func newTestClient(srv *httptest.Server) *Client {
	return NewClient(srv.URL, "ghp_test", srv.Client())
}

// --- Available ---

func TestClient_Available(t *testing.T) {
	if NewClient("", "", nil).Available() {
		t.Error("no token should report unavailable")
	}
	if !NewClient("", "ghp_x", nil).Available() {
		t.Error("token present should report available")
	}
}

// --- ListRepos ---

func TestClient_ListRepos_UserOwnerFallback(t *testing.T) {
	// The owner may be a USER account, not an organisation: /orgs/{owner}/repos
	// 404s for users. The fallback must be the TOKEN'S OWN view (/user/repos —
	// private repos included; /users/{name}/repos serves only public ones),
	// filtered to the requested owner. The form promises "organization or user".
	var sawOrgs, sawUser bool
	srv := ghSrv(t, func(w http.ResponseWriter, r *http.Request) {
		switch {
		case endsWith(r.URL.Path, "/orgs/eyelock/repos"):
			sawOrgs = true
			w.WriteHeader(http.StatusNotFound)
		case endsWith(r.URL.Path, "/user/repos"):
			sawUser = true
			_ = json.NewEncoder(w).Encode([]Repo{
				{FullName: "eyelock/c0-collective-ghAll01", Name: "c0-collective-ghAll01", Private: true},
				{FullName: "someoneelse/their-repo", Name: "their-repo"},
			})
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
	})
	repos, _, err := newTestClient(srv).ListRepos(context.Background(), "eyelock", 1, 30)
	if err != nil {
		t.Fatalf("ListRepos() err = %v", err)
	}
	if !sawOrgs || !sawUser {
		t.Fatalf("expected org attempt then own-view fallback (orgs=%v user=%v)", sawOrgs, sawUser)
	}
	if len(repos) != 1 || repos[0].Name != "c0-collective-ghAll01" || !repos[0].Private {
		t.Fatalf("repos = %+v, want only the owner's rows, private included", repos)
	}
}

func TestAdapter_ListContainers_SkipsArchivedRepos(t *testing.T) {
	// Archived repos accept no new issues or discussions — never offer them
	// in the binding picker.
	srv := ghSrv(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]Repo{
			{FullName: "acme/live", Name: "live"},
			{FullName: "acme/museum", Name: "museum", Archived: true},
		})
	})
	resp, err := NewAdapter(newTestClient(srv), "acme").ListContainers(context.Background(), contract.ListContainersRequest{PageSize: 8})
	if err != nil {
		t.Fatalf("ListContainers() err = %v", err)
	}
	if len(resp.Containers) != 1 || resp.Containers[0].Ref != "acme/live" {
		t.Fatalf("containers = %+v, want the archived repo dropped", resp.Containers)
	}
}

// --- CreateIssue ---

func TestClient_CreateIssue(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || !endsWith(r.URL.Path, "/issues") {
			t.Errorf("unexpected %s %s", r.Method, r.URL.Path)
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(Issue{Number: 42, Title: "Fix bug", State: "open"})
	})
	issue, err := newTestClient(srv).CreateIssue(context.Background(), "acme", "platform", "Fix bug", "details", nil)
	if err != nil || issue.Number != 42 {
		t.Fatalf("CreateIssue() = %v, %v", issue, err)
	}
}

// --- CreateComment ---

func TestClient_CreateComment(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(IssueComment{ID: 99, Body: "looks good"})
	})
	comment, err := newTestClient(srv).CreateComment(context.Background(), "acme", "platform", 42, "looks good")
	if err != nil || comment.ID != 99 {
		t.Fatalf("CreateComment() = %v, %v", comment, err)
	}
}

// --- DeleteComment ---

func TestClient_DeleteComment(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	if err := newTestClient(srv).DeleteComment(context.Background(), "acme", "platform", 99); err != nil {
		t.Fatalf("DeleteComment() err = %v", err)
	}
}

// --- ParseThreadRef / ThreadRef ---

func TestParseThreadRef(t *testing.T) {
	owner, repo, n, err := ParseThreadRef("acme/platform/42")
	if err != nil || owner != "acme" || repo != "platform" || n != 42 {
		t.Fatalf("ParseThreadRef() = %q %q %d %v", owner, repo, n, err)
	}
	if _, _, _, err := ParseThreadRef("bad/ref"); err == nil {
		t.Error("expected error for invalid ref")
	}
}

func TestThreadRef(t *testing.T) {
	if got := ThreadRef("acme", "platform", 42); got != "acme/platform/42" {
		t.Errorf("ThreadRef() = %q", got)
	}
}

// --- CommentMessageRef ---

func TestCommentMessageRef(t *testing.T) {
	ref := CommentMessageRef(99)
	if ref != "comment:99" {
		t.Errorf("CommentMessageRef() = %q", ref)
	}
	id, err := ParseCommentMessageRef(ref)
	if err != nil || id != 99 {
		t.Fatalf("ParseCommentMessageRef() = %d %v", id, err)
	}
	if _, err := ParseCommentMessageRef("notacomment"); err == nil {
		t.Error("expected error for non-comment ref")
	}
}

func endsWith(s, suffix string) bool {
	return len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix
}
