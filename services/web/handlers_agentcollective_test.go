package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const collectiveRefusal = `{"status":"denied","reason":"the collective runs this agent"}`

func TestHandleAgentDetail_collectiveOwned(t *testing.T) {
	reg := agentDetailReg(`{"agent_id":"a1","name":"Bot","owner_scope":"collective","runtime_url":"https://runtime.example/x"}`)
	s := newTestServer(t, reg, nil, nil)

	rec := httptest.NewRecorder()
	s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "acme", "id": "a1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("code=%d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"Owner: <strong>the collective</strong>",
		"The collective runs this agent, so it takes no questions or reviews.",
		"Consider consultancy",
		`id="consultancy-dialog"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("page missing %q", want)
		}
	}
	for _, not := range []string{
		"Ask a question", "Start a review", `id="ask-question-dialog"`, `id="start-review-dialog"`,
		"owner's inbox", "owner's own runtime", "Only the agent's owner",
	} {
		if strings.Contains(body, not) {
			t.Errorf("page should not contain %q", not)
		}
	}
}

// A refusal from the gateway reaches the member as written, not as a 502.
func TestCollectiveOwnedRefusalIsRelayed(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/interactions", http.StatusConflict, collectiveRefusal)
	s := newTestServer(t, newFake(), gw, nil)

	for name, tc := range map[string]struct {
		handle http.HandlerFunc
		form   string
	}{
		"ask":          {s.handleAskQuestion, "question=why"},
		"review":       {s.handleStartReview, "topic=t&text=x"},
		"start ask":    {s.startCreateQuestion, "agent_id=a1&question=why"},
		"start review": {s.startCreateReview, "agent_id=a1&topic=t&text=x"},
	} {
		rec := httptest.NewRecorder()
		tc.handle(rec, ctxReq(http.MethodPost, "/x", tc.form, map[string]string{"id": "a1"}))
		if rec.Code >= http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "the collective runs this agent") {
			t.Errorf("%s: code=%d, refusal shown=%v", name, rec.Code, strings.Contains(rec.Body.String(), "the collective runs this agent"))
		}
	}
}

// An ask answered by a collective-owned agent has no owner to continue with.
func TestAskDetail_noHandoffForCollectiveAgent(t *testing.T) {
	reg, gw := handoffFakes(t)
	reg.onList(http.MethodGet, "/v1/agents", http.StatusOK,
		`[{"agent_id":"`+hAgent+`","name":"tomatoes","owner_scope":"collective"}]`, "")
	gw.on(http.MethodGet, "/v1/interactions/"+hAskID, http.StatusOK, askInteractionBody())
	gw.on(http.MethodGet, "/v1/collab/ask/"+hAskID+"/transitions", http.StatusOK, `{"transitions":[]}`)
	s := newTestServer(t, reg, gw, nil)

	d, _ := s.collabDetail(ctxReq(http.MethodGet, "/x", "", nil).Context(), testSession(), "ask:"+hAskID)
	if d.HasHandoff() {
		t.Error("a collective-owned agent's ask must offer no review")
	}
	if !strings.Contains(d.ReplyNote, "The collective runs this agent") {
		t.Errorf("reply note = %q", d.ReplyNote)
	}
}

// The collective's agents are in no listing a member can read: the page comes
// from the registry's access check, for those it allows.
func TestHandleAgentDetail_collectiveAgentNotListed(t *testing.T) {
	const agent = `"agent":{"agent_id":"a1","name":"Bot","owner_scope":"collective","description":"Helps.",` +
		`"system_prompt":"SECRET-PROMPT","runtime_url":"https://runtime.example/x"}`

	for name, tc := range map[string]struct {
		access string
		code   int
	}{
		"may use it":     {`{` + agent + `,"access":{"allowed":true,"level":"full"}}`, http.StatusOK},
		"may not use it": {`{` + agent + `,"access":{"allowed":false,"level":"denied"}}`, http.StatusNotFound},
		"a member's own agent, in another workspace": {
			`{"agent":{"agent_id":"a1","name":"Bot","owner_scope":"partner"},"access":{"allowed":true}}`, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			reg := newFake()
			reg.on(http.MethodGet, "/v1/workspaces/__collective__/agents", http.StatusForbidden, `{}`)
			reg.on(http.MethodGet, "/v1/agents/a1/access", http.StatusOK, tc.access)
			s := newTestServer(t, reg, nil, nil)

			rec := httptest.NewRecorder()
			s.handleAgentDetail(rec, ctxReq(http.MethodGet, "/x", "", map[string]string{"slug": "__collective__", "id": "a1"}))
			if rec.Code != tc.code {
				t.Fatalf("code=%d, want %d", rec.Code, tc.code)
			}
			body := rec.Body.String()
			if tc.code != http.StatusOK {
				if strings.Contains(body, "Bot") || strings.Contains(body, "Helps.") {
					t.Error("a refusal must show nothing of the agent")
				}
				return
			}
			for _, want := range []string{
				"Run by <strong>the collective</strong>", "Helps.", "Ask this agent",
				"Consider consultancy", `id="consultancy-dialog"`,
			} {
				if !strings.Contains(body, want) {
					t.Errorf("page missing %q", want)
				}
			}
			for _, not := range []string{
				"Ask a question", "Start a review", "SECRET-PROMPT", "runtime.example",
				`action="/workspace/agents/`, "/acls", "Withdraw", "/admin/agents/",
			} {
				if strings.Contains(body, not) {
					t.Errorf("page should not contain %q", not)
				}
			}
		})
	}
}
