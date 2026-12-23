package githubissues

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

func newTestAdapter(srv *httptest.Server, org string) *Adapter {
	return NewAdapter(NewClient(srv.URL, "ghp_test", srv.Client()), org)
}

// --- Type / StartIngress ---

func TestAdapter_Type(t *testing.T) {
	if got := (&Adapter{client: &Client{}}).Type(); got != "github-issues" {
		t.Errorf("Type() = %q", got)
	}
}

func TestAdapter_StartIngress_Noop(t *testing.T) {
	if err := (&Adapter{}).StartIngress(context.Background(), nil); err != nil {
		t.Errorf("StartIngress() = %v", err)
	}
}

// --- ListContainers ---

func TestAdapter_ListContainers(t *testing.T) {
	repos := []Repo{
		{FullName: "acme/platform", Name: "platform", Private: false},
		{FullName: "acme/secret", Name: "secret", Private: true},
	}
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(repos)
	})
	a := newTestAdapter(srv, "acme")
	resp, err := a.ListContainers(context.Background(), contract.ListContainersRequest{CollectiveID: "c1"})
	if err != nil || len(resp.Containers) != 2 {
		t.Fatalf("ListContainers() = %d containers, %v", len(resp.Containers), err)
	}
	for _, c := range resp.Containers {
		if c.Adapter != "github-issues" {
			t.Errorf("Adapter = %q", c.Adapter)
		}
	}
}

func TestAdapter_ListContainers_VisibilityFilter(t *testing.T) {
	repos := []Repo{
		{FullName: "acme/pub", Name: "pub", Private: false},
		{FullName: "acme/priv", Name: "priv", Private: true},
	}
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(repos)
	})
	a := newTestAdapter(srv, "acme")
	resp, _ := a.ListContainers(context.Background(), contract.ListContainersRequest{Visibility: "public"})
	if len(resp.Containers) != 1 || resp.Containers[0].Name != "pub" {
		t.Errorf("expected 1 public repo, got %v", resp.Containers)
	}
}

// --- OpenTask ---

func TestAdapter_OpenTask_Success(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(Issue{Number: 7, Title: "bug fix"})
	})
	a := newTestAdapter(srv, "")
	extRef, err := a.OpenTask(context.Background(), task.OpenTaskRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		ContainerRef: contract.Container{Ref: "acme/platform"},
		Title:        "bug fix",
		Body:         "details",
	})
	if err != nil {
		t.Fatalf("OpenTask() err = %v", err)
	}
	if extRef.Adapter != "github-issues" {
		t.Errorf("Adapter = %q", extRef.Adapter)
	}
	if extRef.ThreadRef != "acme/platform/7" {
		t.Errorf("ThreadRef = %q, want acme/platform/7", extRef.ThreadRef)
	}
}

func TestAdapter_OpenTask_InvalidContainer(t *testing.T) {
	a := &Adapter{client: &Client{client: http.DefaultClient}}
	_, err := a.OpenTask(context.Background(), task.OpenTaskRequest{
		ContainerRef: contract.Container{Ref: "bad-ref"},
	})
	if err == nil {
		t.Error("expected error for invalid container ref")
	}
}

// --- CommentOnTask ---

func TestAdapter_CommentOnTask(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(IssueComment{ID: 55, Body: "LGTM"})
	})
	a := newTestAdapter(srv, "")
	extRef, err := a.CommentOnTask(context.Background(), task.CommentRequest{
		ExternalRef: contract.ExternalRef{Adapter: "github-issues", ThreadRef: "acme/platform/7"},
		Body:        "LGTM",
	})
	if err != nil {
		t.Fatalf("CommentOnTask() err = %v", err)
	}
	if extRef.MessageRef != "comment:55" {
		t.Errorf("MessageRef = %q, want comment:55", extRef.MessageRef)
	}
	if extRef.ThreadRef != "acme/platform/7" {
		t.Errorf("ThreadRef = %q", extRef.ThreadRef)
	}
}

// --- EditComment ---

func TestAdapter_EditComment(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(IssueComment{ID: 55, Body: "updated"})
	})
	a := newTestAdapter(srv, "")
	_, err := a.EditComment(context.Background(), task.EditCommentRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "comment:55"},
		NewBody:     "updated",
	})
	if err != nil {
		t.Fatalf("EditComment() err = %v", err)
	}
}

// --- DeleteComment ---

func TestAdapter_DeleteComment(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})
	a := newTestAdapter(srv, "")
	if err := a.DeleteComment(context.Background(), task.DeleteCommentRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "comment:55"},
	}); err != nil {
		t.Fatalf("DeleteComment() err = %v", err)
	}
}

// --- CloseTask ---

func TestAdapter_CloseTask(t *testing.T) {
	srv := ghSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(Issue{Number: 7, State: "closed"})
	})
	a := newTestAdapter(srv, "")
	extRef, err := a.CloseTask(context.Background(), task.CloseTaskRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "acme/platform/7"},
	})
	if err != nil {
		t.Fatalf("CloseTask() err = %v", err)
	}
	if extRef.ThreadRef != "acme/platform/7" {
		t.Errorf("ThreadRef = %q", extRef.ThreadRef)
	}
}

// --- pageFromCursor ---

func TestPageFromCursor(t *testing.T) {
	cases := map[string]int{
		"":  1,
		"2": 2,
		"https://api.github.com/orgs/acme/repos?page=3&per_page=50": 3,
		"garbage": 1,
		"0":       1, // 0 is not a valid GitHub page → fallback
	}
	for in, want := range cases {
		if got := pageFromCursor(in); got != want {
			t.Errorf("pageFromCursor(%q) = %d, want %d", in, got, want)
		}
	}
}

// --- mapStatusToGitHub ---

func TestMapStatusToGitHub(t *testing.T) {
	if mapStatusToGitHub(nil) != nil {
		t.Error("nil input should give nil")
	}
	closed := "closed"
	if s := mapStatusToGitHub(&closed); s == nil || *s != "closed" {
		t.Errorf("closed → %v", s)
	}
	open := "open"
	if s := mapStatusToGitHub(&open); s == nil || *s != "open" {
		t.Errorf("open → %v", s)
	}
	inProgress := "in_progress"
	if s := mapStatusToGitHub(&inProgress); s == nil || *s != "open" {
		t.Errorf("in_progress → %v (want open)", s)
	}
}
