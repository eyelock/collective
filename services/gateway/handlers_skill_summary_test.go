package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

// enabledSkillsPreview drives the GET /v1/agents/{id}/skills handler the same
// way safeguardsPreview drives its sibling.
func enabledSkillsPreview(s *server, partnerID, agentID string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handleAgentEnabledSkills(rec, ctxReq(http.MethodGet, "/v1/agents/x/skills", "", partnerID, vSlug, map[string]string{"id": agentID}))
	return rec
}

func TestHandleAgentEnabledSkills(t *testing.T) {
	t.Run("no caller identity → 500", func(t *testing.T) {
		s := interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{})
		if rec := enabledSkillsPreview(s, "", vUUID); rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})

	t.Run("agent_id not a UUID → 400", func(t *testing.T) {
		s := interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{})
		if rec := enabledSkillsPreview(s, vCaller, "nope"); rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("agent not found → 404", func(t *testing.T) {
		s := interactServer(fakeAccessResolver{err: errAgentNotFound}, &fakeQuestionStore{}, &fakeOutboxStore{})
		if rec := enabledSkillsPreview(s, vCaller, vUUID); rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("registry unreachable → 502", func(t *testing.T) {
		s := interactServer(fakeAccessResolver{err: errors.New("connection refused")}, &fakeQuestionStore{}, &fakeOutboxStore{})
		if rec := enabledSkillsPreview(s, vCaller, vUUID); rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})

	t.Run("access denied → 404 (NFR10 silent denial, not 403)", func(t *testing.T) {
		reg := fakeAccessResolver{resp: &registryAccessResponse{
			Agent:  registryAgent{ID: vUUID, Name: "secret-agent"},
			Access: registryAccessDecision{Allowed: false, Reason: "no acl grant"},
		}}
		s := interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{})
		rec := enabledSkillsPreview(s, vCaller, vUUID)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (denial must be indistinguishable from absence)", rec.Code)
		}
	})

	t.Run("allowed → 200 with id/name/description, never a body", func(t *testing.T) {
		reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
		s := interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{})
		s.skillRuntime = fakeSkillStore{summary: []skillSummaryRow{
			{ID: "s1", Name: "property-law", Description: "Advises on UK property transactions."},
		}}
		rec := enabledSkillsPreview(s, vCaller, vUUID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got []skillSummaryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 1 || got[0].ID != "s1" || got[0].Name != "property-law" || got[0].Description == "" {
			t.Fatalf("got %+v, want the one skill summary", got)
		}
	})

	t.Run("nil skillRuntime → empty list, not an error", func(t *testing.T) {
		reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
		s := interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{})
		s.skillRuntime = nil
		rec := enabledSkillsPreview(s, vCaller, vUUID)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got []skillSummaryResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 0 {
			t.Fatalf("got %+v, want empty", got)
		}
	})

	t.Run("store error → 500", func(t *testing.T) {
		reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
		s := interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{})
		s.skillRuntime = fakeSkillStore{summaryErr: errors.New("db down")}
		rec := enabledSkillsPreview(s, vCaller, vUUID)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}
