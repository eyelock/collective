package projectsuggest

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

type fakeStore struct {
	collabs []Collaborator
	err     error
}

func (f *fakeStore) RecentCollaborators(_ context.Context, _, _ string, _ time.Time, _ int) ([]Collaborator, error) {
	return f.collabs, f.err
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testDeps(store Store) *Deps {
	return &Deps{Store: store, Collectives: happyResolver{}, Logger: discardLogger()}
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"

func ctxReq(method, target string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	return r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", ""))
}

func TestBuildProjectSuggestion(t *testing.T) {
	t.Run("single partner is not multi-Partner → no suggestion", func(t *testing.T) {
		collabs := []Collaborator{
			{OwnerPartner: "p1", OwnerUsername: "sam", AgentID: "a1", AgentName: "struct", Interactions: 5},
		}
		if _, ok := buildProjectSuggestion(collabs, 2); ok {
			t.Error("expected no suggestion for a single partner")
		}
	})
	t.Run("two partners → suggestion with deduped agents + summed totals", func(t *testing.T) {
		collabs := []Collaborator{
			{OwnerPartner: "p1", OwnerUsername: "sam", AgentID: "a1", AgentName: "scheduling", Interactions: 2},
			{OwnerPartner: "p1", OwnerUsername: "sam", AgentID: "a1", AgentName: "scheduling", Interactions: 0}, // dup agent
			{OwnerPartner: "p2", OwnerUsername: "marcus", AgentID: "a2", AgentName: "property", Interactions: 5},
		}
		sug, ok := buildProjectSuggestion(collabs, 2)
		if !ok {
			t.Fatal("expected a suggestion")
		}
		if len(sug.Partners) != 2 {
			t.Fatalf("partners = %d, want 2", len(sug.Partners))
		}
		// Most-engaged first: marcus (5) before sam (2).
		if sug.Partners[0].Username != "marcus" {
			t.Errorf("partners[0] = %q, want marcus", sug.Partners[0].Username)
		}
		if len(sug.Agents) != 2 {
			t.Errorf("agents = %d, want 2 (deduped)", len(sug.Agents))
		}
		if sug.TotalInteractions != 7 {
			t.Errorf("total = %d, want 7", sug.TotalInteractions)
		}
	})
}

func suggestReq(d *Deps, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	d.HandleProjectSuggestions(rec, ctxReq(http.MethodGet, target))
	return rec
}

func TestHandleProjectSuggestions(t *testing.T) {
	t.Run("query failure → 500", func(t *testing.T) {
		rec := suggestReq(testDeps(&fakeStore{err: errors.New("boom")}), "/v1/projects/suggestions")
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d", rec.Code)
		}
	})
	t.Run("bad since → 400", func(t *testing.T) {
		rec := suggestReq(testDeps(&fakeStore{}), "/v1/projects/suggestions?since=notadate")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d", rec.Code)
		}
	})
	t.Run("fewer than 2 partners → suggested=false", func(t *testing.T) {
		ds := &fakeStore{collabs: []Collaborator{{OwnerPartner: "p1", OwnerUsername: "sam", AgentID: "a1", AgentName: "x", Interactions: 3}}}
		rec := suggestReq(testDeps(ds), "/v1/projects/suggestions")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var resp ProjectSuggestionResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &resp)
		if resp.Suggested {
			t.Error("expected suggested=false")
		}
	})
	t.Run("two+ partners → suggested=true", func(t *testing.T) {
		ds := &fakeStore{collabs: []Collaborator{
			{OwnerPartner: "p1", OwnerUsername: "sam", AgentID: "a1", AgentName: "scheduling", Interactions: 2},
			{OwnerPartner: "p2", OwnerUsername: "marcus", AgentID: "a2", AgentName: "property", Interactions: 4},
		}}
		rec := suggestReq(testDeps(ds), "/v1/projects/suggestions")
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d", rec.Code)
		}
		var resp ProjectSuggestionResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if !resp.Suggested || resp.Suggestion == nil || len(resp.Suggestion.Partners) != 2 {
			t.Fatalf("resp = %+v", resp)
		}
	})
}
