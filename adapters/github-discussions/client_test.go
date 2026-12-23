package githubdiscussions

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func gqlSrv(t *testing.T, handler http.HandlerFunc) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return srv
}

func newTestClient(srv *httptest.Server) *Client {
	return NewClient(srv.URL, "ghp_test", srv.Client())
}

// gqlResp encodes a GraphQL {"data": v} response.
func gqlResp(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"data": v})
}

// dispatchGQL routes GraphQL requests based on query content. The body is
// restored onto r after the routing peek so a handler can decode variables
// itself (e.g. to assert a pagination cursor was sent).
func dispatchGQL(t *testing.T, handlers map[string]http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("gql request read: %v", err)
			http.Error(w, "bad request", 400)
			return
		}
		var req struct {
			Query string `json:"query"`
		}
		if err := json.Unmarshal(raw, &req); err != nil {
			t.Errorf("gql request decode: %v", err)
			http.Error(w, "bad request", 400)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		for key, h := range handlers {
			if strings.Contains(req.Query, key) {
				h(w, r)
				return
			}
		}
		t.Errorf("unhandled query: %s", req.Query)
		http.Error(w, "unhandled", 500)
	}
}

// --- Available ---------------------------------------------------------------

func TestClientAvailable_WithToken(t *testing.T) {
	if !NewClient("https://api.github.com", "tok", nil).Available() {
		t.Error("expected Available() true")
	}
}

func TestClientAvailable_NoToken(t *testing.T) {
	if NewClient("https://api.github.com", "", nil).Available() {
		t.Error("expected Available() false")
	}
}

// --- ListCategories ----------------------------------------------------------

func TestClient_ListCategories(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"ListCategories": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"repository": map[string]any{
					"discussionCategories": map[string]any{
						"nodes": []map[string]any{
							{"id": "DIC_kwABC", "name": "General"},
							{"id": "DIC_kwDEF", "name": "Q&A"},
						},
					},
				},
			})
		},
	}))
	cats, err := newTestClient(srv).ListCategories(context.Background(), "acme", "platform")
	if err != nil {
		t.Fatalf("ListCategories err = %v", err)
	}
	if len(cats) != 2 || cats[0].Name != "General" {
		t.Errorf("cats = %+v", cats)
	}
}

func TestClient_ListCategories_PagesThroughAllResults(t *testing.T) {
	// A repo with >50 categories used to silently truncate to the first page
	// (#488) — the client must keep paging while hasNextPage is true.
	calls := 0
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"ListCategories": func(w http.ResponseWriter, r *http.Request) {
			calls++
			var req struct {
				Variables struct {
					After string `json:"after"`
				} `json:"variables"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if calls == 1 {
				if req.Variables.After != "" {
					t.Errorf("first call after = %q, want empty", req.Variables.After)
				}
				gqlResp(w, map[string]any{
					"repository": map[string]any{
						"discussionCategories": map[string]any{
							"nodes":    []map[string]any{{"id": "DIC_1", "name": "General"}},
							"pageInfo": map[string]any{"hasNextPage": true, "endCursor": "cursor-1"},
						},
					},
				})
				return
			}
			if req.Variables.After != "cursor-1" {
				t.Errorf("second call after = %q, want cursor-1", req.Variables.After)
			}
			gqlResp(w, map[string]any{
				"repository": map[string]any{
					"discussionCategories": map[string]any{
						"nodes":    []map[string]any{{"id": "DIC_2", "name": "Ideas"}},
						"pageInfo": map[string]any{"hasNextPage": false, "endCursor": ""},
					},
				},
			})
		},
	}))
	cats, err := newTestClient(srv).ListCategories(context.Background(), "acme", "platform")
	if err != nil {
		t.Fatalf("ListCategories err = %v", err)
	}
	if calls != 2 {
		t.Fatalf("graphql calls = %d, want 2", calls)
	}
	if len(cats) != 2 || cats[0].Name != "General" || cats[1].Name != "Ideas" {
		t.Errorf("cats = %+v, want both pages merged", cats)
	}
}

// --- RepositoryID ------------------------------------------------------------

func TestClient_RepositoryID(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"RepoID": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{"repository": map[string]any{"id": "R_kgABC"}})
		},
	}))
	id, err := newTestClient(srv).RepositoryID(context.Background(), "acme", "platform")
	if err != nil || id != "R_kgABC" {
		t.Fatalf("RepositoryID = %q, %v", id, err)
	}
}

// --- CreateDiscussion --------------------------------------------------------

func TestClient_CreateDiscussion(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"CreateDiscussion": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"createDiscussion": map[string]any{
					"discussion": map[string]any{"id": "D_kwABC", "number": 5, "url": "https://github.com/acme/platform/discussions/5"},
				},
			})
		},
	}))
	disc, err := newTestClient(srv).CreateDiscussion(context.Background(), "R_kgABC", "DIC_kwABC", "Hello", "World")
	if err != nil || disc.Number != 5 || disc.ID != "D_kwABC" {
		t.Fatalf("CreateDiscussion = %+v, %v", disc, err)
	}
}

// --- DiscussionID ------------------------------------------------------------

func TestClient_DiscussionID(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"DiscussionID": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"repository": map[string]any{
					"discussion": map[string]any{"id": "D_kwXYZ"},
				},
			})
		},
	}))
	id, err := newTestClient(srv).DiscussionID(context.Background(), "acme", "platform", 3)
	if err != nil || id != "D_kwXYZ" {
		t.Fatalf("DiscussionID = %q, %v", id, err)
	}
}

// --- AddComment --------------------------------------------------------------

func TestClient_AddComment(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"AddComment": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"addDiscussionComment": map[string]any{
					"comment": map[string]any{"id": "DC_kwABC"},
				},
			})
		},
	}))
	comment, err := newTestClient(srv).AddComment(context.Background(), "D_kwXYZ", "Nice!")
	if err != nil || comment.ID != "DC_kwABC" {
		t.Fatalf("AddComment = %+v, %v", comment, err)
	}
}

// --- UpdateComment -----------------------------------------------------------

func TestClient_UpdateComment(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"UpdateComment": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"updateDiscussionComment": map[string]any{"comment": map[string]any{"id": "DC_kwABC"}},
			})
		},
	}))
	if err := newTestClient(srv).UpdateComment(context.Background(), "DC_kwABC", "Updated body"); err != nil {
		t.Fatalf("UpdateComment err = %v", err)
	}
}

// --- DeleteComment -----------------------------------------------------------

func TestClient_DeleteComment(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"DeleteComment": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"deleteDiscussionComment": map[string]any{"clientMutationId": nil},
			})
		},
	}))
	if err := newTestClient(srv).DeleteComment(context.Background(), "DC_kwABC"); err != nil {
		t.Fatalf("DeleteComment err = %v", err)
	}
}

// --- UpdateDiscussion --------------------------------------------------------

func TestClient_UpdateDiscussion(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"UpdateDiscussion": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"updateDiscussion": map[string]any{"discussion": map[string]any{"id": "D_kwABC"}},
			})
		},
	}))
	if err := newTestClient(srv).UpdateDiscussion(context.Background(), "D_kwABC", "New body"); err != nil {
		t.Fatalf("UpdateDiscussion err = %v", err)
	}
}

// --- CloseDiscussion ---------------------------------------------------------

func TestClient_CloseDiscussion(t *testing.T) {
	srv := gqlSrv(t, dispatchGQL(t, map[string]http.HandlerFunc{
		"CloseDiscussion": func(w http.ResponseWriter, _ *http.Request) {
			gqlResp(w, map[string]any{
				"closeDiscussion": map[string]any{"discussion": map[string]any{"number": 5}},
			})
		},
	}))
	if err := newTestClient(srv).CloseDiscussion(context.Background(), "D_kwABC"); err != nil {
		t.Fatalf("CloseDiscussion err = %v", err)
	}
}

// --- GraphQL error response --------------------------------------------------

func TestClient_GraphQLError(t *testing.T) {
	srv := gqlSrv(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"errors": []map[string]any{{"message": "Not Found"}},
		})
	})
	_, err := newTestClient(srv).RepositoryID(context.Background(), "bad", "repo")
	if err == nil || !strings.Contains(err.Error(), "Not Found") {
		t.Errorf("expected GraphQL error, got %v", err)
	}
}
