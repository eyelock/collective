package jira

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

// routeSrv builds a fake REST server that dispatches on method+path prefix.
func routeSrv(t *testing.T, routes map[string]http.HandlerFunc) *httptest.Server {
	t.Helper()
	return jiraSrv(t, func(w http.ResponseWriter, r *http.Request) {
		key := r.Method + " " + r.URL.Path
		for pat, h := range routes {
			if strings.HasPrefix(key, pat) || key == pat {
				h(w, r)
				return
			}
		}
		t.Logf("unmatched route: %s — returning 204", key)
		w.WriteHeader(http.StatusNoContent)
	})
}

func jsonResp(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// --- ListContainers ----------------------------------------------------------

func TestAdapter_ListContainers(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"GET /rest/api/3/project/search": func(w http.ResponseWriter, _ *http.Request) {
			jsonResp(w, http.StatusOK, map[string]any{
				"values": []map[string]any{{"key": "PROJ", "name": "My Project"}},
				"isLast": true,
			})
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	resp, err := a.ListContainers(context.Background(), contract.ListContainersRequest{PageSize: 10})
	if err != nil || len(resp.Containers) != 1 {
		t.Fatalf("ListContainers = %+v, %v", resp, err)
	}
	if resp.Containers[0].Ref != "PROJ" {
		t.Errorf("Ref = %q, want PROJ", resp.Containers[0].Ref)
	}
}

func TestAdapter_ListContainers_NameFilter(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"GET /rest/api/3/project/search": func(w http.ResponseWriter, _ *http.Request) {
			jsonResp(w, http.StatusOK, map[string]any{
				"values": []map[string]any{
					{"key": "PROJ", "name": "My Project"},
					{"key": "SEC", "name": "Security"},
				},
				"isLast": true,
			})
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	resp, err := a.ListContainers(context.Background(), contract.ListContainersRequest{NameFilter: "security"})
	if err != nil || len(resp.Containers) != 1 || resp.Containers[0].Ref != "SEC" {
		t.Fatalf("ListContainers with filter = %+v, %v", resp, err)
	}
}

// --- OpenTask ----------------------------------------------------------------

func TestAdapter_OpenTask(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"POST /rest/api/3/issue": func(w http.ResponseWriter, _ *http.Request) {
			jsonResp(w, http.StatusCreated, map[string]any{"key": "PROJ-42"})
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	ref, err := a.OpenTask(context.Background(), task.OpenTaskRequest{
		ContainerRef: contract.Container{Ref: "PROJ"},
		Title:        "Fix it",
		Body:         "Details",
	})
	if err != nil || ref.ThreadRef != "PROJ-42" {
		t.Fatalf("OpenTask = %+v, %v", ref, err)
	}
}

func TestAdapter_OpenTask_EmptyContainer(t *testing.T) {
	a := NewAdapter(newJIRATestClient(jiraSrv(t, func(w http.ResponseWriter, _ *http.Request) {})))
	_, err := a.OpenTask(context.Background(), task.OpenTaskRequest{ContainerRef: contract.Container{Ref: ""}})
	if err != task.ErrUnsupported {
		t.Errorf("expected ErrUnsupported, got %v", err)
	}
}

// --- CommentOnTask -----------------------------------------------------------

func TestAdapter_CommentOnTask(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"POST /rest/api/3/issue/PROJ-1/comment": func(w http.ResponseWriter, _ *http.Request) {
			jsonResp(w, http.StatusCreated, map[string]any{"id": "555"})
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	ref, err := a.CommentOnTask(context.Background(), task.CommentRequest{
		Body:        "LGTM",
		ExternalRef: contract.ExternalRef{ThreadRef: "PROJ-1"},
	})
	if err != nil || ref.MessageRef != "555" {
		t.Fatalf("CommentOnTask = %+v, %v", ref, err)
	}
}

// --- EditComment -------------------------------------------------------------

func TestAdapter_EditComment(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"PUT /rest/api/3/issue/PROJ-1/comment/555": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	_, err := a.EditComment(context.Background(), task.EditCommentRequest{
		NewBody:     "Updated",
		ExternalRef: contract.ExternalRef{ThreadRef: "PROJ-1", MessageRef: "555"},
	})
	if err != nil {
		t.Fatalf("EditComment err = %v", err)
	}
}

// --- DeleteComment -----------------------------------------------------------

func TestAdapter_DeleteComment(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"DELETE /rest/api/3/issue/PROJ-1/comment/555": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	if err := a.DeleteComment(context.Background(), task.DeleteCommentRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "PROJ-1", MessageRef: "555"},
	}); err != nil {
		t.Fatalf("DeleteComment err = %v", err)
	}
}

// --- CloseTask ---------------------------------------------------------------

func TestAdapter_CloseTask(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"GET /rest/api/3/issue/PROJ-1/transitions": func(w http.ResponseWriter, _ *http.Request) {
			jsonResp(w, http.StatusOK, map[string]any{
				"transitions": []map[string]any{{"id": "31", "name": "Done"}},
			})
		},
		"POST /rest/api/3/issue/PROJ-1/transitions": func(w http.ResponseWriter, _ *http.Request) {
			jsonResp(w, http.StatusCreated, map[string]any{})
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	_, err := a.CloseTask(context.Background(), task.CloseTaskRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "PROJ-1"},
	})
	if err != nil {
		t.Fatalf("CloseTask err = %v", err)
	}
}

// --- UpdateTask --------------------------------------------------------------

func TestAdapter_UpdateTask(t *testing.T) {
	srv := routeSrv(t, map[string]http.HandlerFunc{
		"PUT /rest/api/3/issue/PROJ-5": func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNoContent)
		},
	})
	a := NewAdapter(newJIRATestClient(srv))
	title := "Updated title"
	_, err := a.UpdateTask(context.Background(), task.UpdateTaskRequest{
		ExternalRef: contract.ExternalRef{ThreadRef: "PROJ-5"},
		Title:       &title,
	})
	if err != nil {
		t.Fatalf("UpdateTask err = %v", err)
	}
}
