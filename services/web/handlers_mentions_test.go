package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHandleMentionCandidates(t *testing.T) {
	reg := newFake().
		on(http.MethodGet, "/v1/members", 200, `[{"username":"sam"},{"username":"alice"}]`).
		on(http.MethodGet, "/v1/agents", 200, `[{"name":"tell-me-a-joke"}]`)
	srv := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	srv.handleMentionCandidates(rec, ctxReq(http.MethodGet, "/mention-candidates", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var out struct {
		Candidates []mentionCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v (%s)", err, rec.Body.String())
	}
	// Sorted by handle: alice, sam, tell-me-a-joke.
	if len(out.Candidates) != 3 {
		t.Fatalf("want 3 candidates, got %d: %+v", len(out.Candidates), out.Candidates)
	}
	if out.Candidates[0].Handle != "alice" || out.Candidates[0].Kind != "member" {
		t.Errorf("first = %+v, want alice/member", out.Candidates[0])
	}
	if out.Candidates[2].Handle != "tell-me-a-joke" || out.Candidates[2].Kind != "agent" {
		t.Errorf("last = %+v, want tell-me-a-joke/agent", out.Candidates[2])
	}
}

func TestHandleMentionCandidates_UpstreamDown(t *testing.T) {
	// Both reads fail → empty list, never a broken response.
	reg := newFake().
		on(http.MethodGet, "/v1/members", http.StatusInternalServerError, `{}`).
		on(http.MethodGet, "/v1/agents", http.StatusInternalServerError, `{}`)
	srv := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	srv.handleMentionCandidates(rec, ctxReq(http.MethodGet, "/mention-candidates", "", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var out struct {
		Candidates []mentionCandidate `json:"candidates"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(out.Candidates) != 0 {
		t.Errorf("want empty, got %+v", out.Candidates)
	}
}
