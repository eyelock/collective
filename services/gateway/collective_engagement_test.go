package main

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
)

// An agent the collective owns has no owner to take a question or a review, so
// both are refused plainly; asking it and turns on an open review still work.
func TestHandleInteract_CollectiveOwnedAgent(t *testing.T) {
	access := func() *registryAccessResponse {
		ar := allowedAccess("tell-me-a-joke")
		ar.Agent.OwnerPartner, ar.Agent.OwnerUsername, ar.Agent.OwnerScope = "", "", "collective"
		return ar
	}
	body := func(level, payload string) string {
		return `{"agent_id":"` + vUUID + `","engagement_level":"` + level + `","payload":` + payload + `}`
	}
	for name, b := range map[string]string{
		"question":             body("question", `{"question":"why?"}`),
		"new review":           body("review", `{"topic":"t","text":"x"}`),
		"review from an ask":   body("review", `{"topic":"t","text":"x","source_kind":"ask","source_id":"`+vUUID+`"}`),
		"review, empty thread": body("review", `{"thread_id":"","topic":"t","text":"x"}`),
	} {
		t.Run(name, func(t *testing.T) {
			q := &fakeQuestionStore{}
			rec := interact(interactServer(fakeAccessResolver{resp: access()}, q, &fakeOutboxStore{}), vCaller, b)
			if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), reasonCollectiveRuns) {
				t.Fatalf("status = %d body = %s, want 409 with the refusal", rec.Code, rec.Body.String())
			}
			if q.submitted != nil {
				t.Error("no question should be recorded")
			}
		})
	}

	t.Run("asking the agent still works", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{resp: access()}, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller,
			body("assistant", `{"query":"hi"}`))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
			t.Fatalf("status = %d body = %s", rec.Code, rec.Body.String())
		}
	})

	t.Run("a turn on an open review is not refused", func(t *testing.T) {
		req := apitypes.InteractRequest{EngagementLevel: "review", Payload: json.RawMessage(`{"thread_id":"` + vUUID + `","text":"x"}`)}
		if needsOwner(access().Agent, req) {
			t.Error("a turn on an existing thread must pass")
		}
	})
}
