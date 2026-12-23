package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func jiraSrv(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func newJIRATestClient(srv *httptest.Server) *Client {
	return NewClient(map[string]string{
		"token":    "test-pat",
		"site_url": srv.URL,
	}, srv.Client())
}

// --- ListProjects ------------------------------------------------------------

func TestClient_ListProjects(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "project/search") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"values": []map[string]any{
				{"key": "PROJ", "name": "My Project"},
				{"key": "SEC", "name": "Security"},
			},
			"isLast": true,
		})
	})
	projects, isLast, err := newJIRATestClient(srv).ListProjects(context.Background(), 0, 50)
	if err != nil {
		t.Fatalf("ListProjects err = %v", err)
	}
	if len(projects) != 2 || projects[0].Key != "PROJ" {
		t.Errorf("projects = %+v", projects)
	}
	if !isLast {
		t.Error("expected isLast = true")
	}
}

// --- CreateIssue -------------------------------------------------------------

func TestClient_CreateIssue(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"key": "PROJ-1"})
	})
	issue, err := newJIRATestClient(srv).CreateIssue(context.Background(), "PROJ", "Fix bug", "Details", nil)
	if err != nil || issue.Key != "PROJ-1" {
		t.Fatalf("CreateIssue = %+v, %v", issue, err)
	}
}

func TestClient_CreateIssue_WithLabels(t *testing.T) {
	var gotBody map[string]any
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&gotBody)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"key": "PROJ-2"})
	})
	newJIRATestClient(srv).CreateIssue(context.Background(), "PROJ", "Task", "body", []string{"bug", "urgent"}) //nolint
	fields := gotBody["fields"].(map[string]any)
	labels, ok := fields["labels"]
	if !ok {
		t.Error("expected labels in request body")
	}
	_ = labels
}

// --- UpdateIssue -------------------------------------------------------------

func TestClient_UpdateIssue_Summary(t *testing.T) {
	called := false
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", r.Method)
		}
		called = true
		w.WriteHeader(http.StatusNoContent)
	})
	summary := "New summary"
	if err := newJIRATestClient(srv).UpdateIssue(context.Background(), "PROJ-1", &summary, nil); err != nil {
		t.Fatalf("UpdateIssue err = %v", err)
	}
	if !called {
		t.Error("expected PUT to be called")
	}
}

func TestClient_UpdateIssue_NoFields_NoOp(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		t.Error("should not call API with no fields")
	})
	if err := newJIRATestClient(srv).UpdateIssue(context.Background(), "PROJ-1", nil, nil); err != nil {
		t.Fatalf("UpdateIssue (no-op) err = %v", err)
	}
}

// --- ListTransitions ---------------------------------------------------------

func TestClient_ListTransitions(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "transitions") {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"transitions": []map[string]any{
				{"id": "31", "name": "Done"},
				{"id": "11", "name": "In Progress"},
			},
		})
	})
	transitions, err := newJIRATestClient(srv).ListTransitions(context.Background(), "PROJ-1")
	if err != nil || len(transitions) != 2 {
		t.Fatalf("ListTransitions = %+v, %v", transitions, err)
	}
}

// --- CloseIssue --------------------------------------------------------------

func TestClient_CloseIssue_FindsDoneTransition(t *testing.T) {
	callCount := 0
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		callCount++
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"transitions": []map[string]any{{"id": "31", "name": "Done"}},
			})
			return
		}
		// POST transition
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{})
	})
	if err := newJIRATestClient(srv).CloseIssue(context.Background(), "PROJ-1"); err != nil {
		t.Fatalf("CloseIssue err = %v", err)
	}
	if callCount != 2 {
		t.Errorf("expected 2 calls (GET transitions + POST), got %d", callCount)
	}
}

func TestClient_CloseIssue_NoMatchingTransition(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"transitions": []map[string]any{{"id": "11", "name": "In Progress"}},
			})
		}
	})
	if err := newJIRATestClient(srv).CloseIssue(context.Background(), "PROJ-1"); err == nil {
		t.Error("expected error when no Done transition found")
	}
}

// --- AddComment --------------------------------------------------------------

func TestClient_AddComment(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{"id": "10001"})
	})
	comment, err := newJIRATestClient(srv).AddComment(context.Background(), "PROJ-1", "Looks good!")
	if err != nil || comment.ID != "10001" {
		t.Fatalf("AddComment = %+v, %v", comment, err)
	}
}

// --- UpdateComment -----------------------------------------------------------

func TestClient_UpdateComment(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut {
			t.Errorf("method = %s, want PUT", r.Method)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := newJIRATestClient(srv).UpdateComment(context.Background(), "PROJ-1", "10001", "Updated"); err != nil {
		t.Fatalf("UpdateComment err = %v", err)
	}
}

// --- DeleteComment -----------------------------------------------------------

func TestClient_DeleteComment(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodDelete {
			t.Errorf("method = %s, want DELETE", r.Method)
		}
		w.WriteHeader(http.StatusNoContent)
	})
	if err := newJIRATestClient(srv).DeleteComment(context.Background(), "PROJ-1", "10001"); err != nil {
		t.Fatalf("DeleteComment err = %v", err)
	}
}

// --- HTTP error handling -----------------------------------------------------

func TestClient_HTTPError(t *testing.T) {
	srv := jiraSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	_, _, err := newJIRATestClient(srv).ListProjects(context.Background(), 0, 50)
	if err == nil {
		t.Error("expected error on 401")
	}
}
