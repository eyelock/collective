// agent_nominations_test.go — handler tests for the agent-nomination review
// queue (ADR-0109, #235). Previously untested; added alongside the ADR-0139
// pagination fix so the new behavior (Link header, bare-array body) is
// locked in, mirroring the pattern in contractor_handlers_test.go's
// TestHandleListNominations_Pagination.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeAgentNominationStore struct {
	list    []agentNominationView
	listErr error
}

func (f *fakeAgentNominationStore) AgentForNomination(context.Context, string, string) (agentForNomination, error) {
	return agentForNomination{}, nil
}
func (f *fakeAgentNominationStore) CreateAgentNomination(context.Context, string, string, string, bool, string) (string, error) {
	return "", nil
}
func (f *fakeAgentNominationStore) ListAgentNominations(_ context.Context, _, _ string, limit, offset int) ([]agentNominationView, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if offset >= len(f.list) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.list) || limit <= 0 {
		end = len(f.list)
	}
	return f.list[offset:end], nil
}
func (f *fakeAgentNominationStore) AgentNominationByID(context.Context, string, string) (agentNomination, error) {
	return agentNomination{}, nil
}
func (f *fakeAgentNominationStore) PendingNominationForAgent(context.Context, string, string) (agentNominationStatus, bool, error) {
	return agentNominationStatus{}, false, nil
}
func (f *fakeAgentNominationStore) Approve(context.Context, string, string, string, *bool) (string, error) {
	return "", nil
}
func (f *fakeAgentNominationStore) Decline(context.Context, string, string, string) error {
	return nil
}

func agentNominationServer(allowed bool, store *fakeAgentNominationStore) *server {
	return &server{
		logger:           discardLogger(),
		collectives:      fakeResolver{id: "c-uuid"},
		rbac:             &fakeRBAC{hasAllowed: allowed},
		agentNominations: store,
	}
}

// GET /v1/ownership-transfers gains ADR-0139 pagination (was previously unbounded).
func TestHandleListAgentNominations_Pagination(t *testing.T) {
	nominations := func(n int) []agentNominationView {
		out := make([]agentNominationView, n)
		for i := range out {
			out[i] = agentNominationView{ID: fmt.Sprintf("n%d", i), AgentID: fmt.Sprintf("a%d", i)}
		}
		return out
	}

	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		agentNominationServer(false, &fakeAgentNominationStore{}).
			handleListAgentNominations(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 403)
	})

	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		agentNominationServer(true, &fakeAgentNominationStore{listErr: errors.New("boom")}).
			handleListAgentNominations(rec, req(http.MethodGet, q, "", nil))
		assertCode(t, rec, 500)
	})

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		store := &fakeAgentNominationStore{list: nominations(3)}
		rec := httptest.NewRecorder()
		agentNominationServer(true, store).
			handleListAgentNominations(rec, req(http.MethodGet, q+"&limit=2", "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []agentNominationView
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("agent nominations = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		store := &fakeAgentNominationStore{list: nominations(2)}
		rec := httptest.NewRecorder()
		agentNominationServer(true, store).
			handleListAgentNominations(rec, req(http.MethodGet, q+"&limit=5", "", nil))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}
