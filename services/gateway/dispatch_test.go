package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

const (
	otherPartner     = "99999999-9999-9999-9999-999999999999"
	confirmationID   = "44444444-4444-4444-4444-444444444444"
	runtimeAgentsURL = "https://runtime.example"
)

func grant(level string, change func(*registryAgent)) *registryAccessResponse {
	ar := ownedAccess(otherPartner, "partner")
	ar.Access.Level = level
	if change != nil {
		change(&ar.Agent)
	}
	return ar
}

func approvalGated(a *registryAgent) { a.RequiresApproval = true }
func onRuntime(a *registryAgent)     { a.RuntimeURL = runtimeAgentsURL }

func okRuntime() *fakeRuntime {
	return &fakeRuntime{status: "ok", resp: invokeResponse{Result: map[string]any{"joke": "from the runtime"}}}
}

func TestHandleInteract_BoundedGrantAllowsProbeOnly(t *testing.T) {
	body := func(engagement string) string {
		return `{"agent_id":"` + vUUID + `","engagement_level":"` + engagement + `","payload":{"query":"hi","question":"hi"}}`
	}
	for _, engagement := range []string{"assistant", "ASSISTANT", "question", "review", "consultancy", "discussion"} {
		t.Run(engagement, func(t *testing.T) {
			s := interactServer(fakeAccessResolver{resp: grant("bounded", nil)}, &fakeQuestionStore{}, &fakeOutboxStore{})
			if rec := interact(s, vCaller, body(engagement)); rec.Code != http.StatusForbidden {
				t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body)
			}
		})
	}
	for _, c := range []struct{ level, engagement string }{
		{"bounded", "probe"}, {"bounded", "PROBE"}, {"full", "assistant"}, {"owner", "assistant"},
	} {
		t.Run(c.level+" "+c.engagement, func(t *testing.T) {
			s := interactServer(fakeAccessResolver{resp: grant(c.level, nil)}, &fakeQuestionStore{}, &fakeOutboxStore{})
			if rec := interact(s, vCaller, body(c.engagement)); rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body)
			}
		})
	}
}

// confirmRun confirms a hand-off proposed while the agent was open and local,
// against the registry's answer now.
func confirmRun(t *testing.T, now *registryAccessResponse) (*httptest.ResponseRecorder, ConfirmationDecisionResponse, *fakePendingStore, *fakeRuntime) {
	t.Helper()
	snapshot, err := json.Marshal(grant("full", nil).Agent)
	if err != nil {
		t.Fatal(err)
	}
	s := confirmationServer(fakeAccessResolver{resp: now}, &fakeConfirmationStore{
		rec: &confirmationRecord{
			ID: confirmationID, RequesterPartner: vCaller, AgentID: vUUID, Status: "pending",
			EngagementLevel: "assistant", RequestPayload: json.RawMessage(`{"question":"tell me a joke"}`),
			AgentSnapshot: snapshot,
		},
		confirmN: 1,
	})
	ps, rt := &fakePendingStore{}, okRuntime()
	s.outbox, s.pending, s.runtime = &fakeOutboxStore{}, ps, rt
	rec := decideReq(s, vCaller, confirmationID, "confirm")
	var resp ConfirmationDecisionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	return rec, resp, ps, rt
}

func TestConfirmHandoff_ApprovalGatedAgentWaitsForOwner(t *testing.T) {
	_, resp, ps, rt := confirmRun(t, grant("full", approvalGated))
	if resp.Status != "pending_approval" || len(resp.Result) != 0 {
		t.Errorf("resp = %+v, want pending_approval with no result", resp)
	}
	if ps.parked == nil || ps.parked.CallerPartner != vCaller || ps.parked.OwnerPartner != otherPartner {
		t.Errorf("parked = %+v, want the requester's run queued for the owner", ps.parked)
	}
	if rt.gotURL != "" {
		t.Errorf("agent ran before approval")
	}
}

func TestConfirmHandoff_RunsOnConfiguredRuntime(t *testing.T) {
	_, resp, _, rt := confirmRun(t, grant("full", onRuntime))
	if rt.gotURL != runtimeAgentsURL || !strings.Contains(string(resp.Result), "from the runtime") {
		t.Errorf("runtime url = %q, result = %s", rt.gotURL, resp.Result)
	}
	if resp.Safeguards == nil {
		t.Errorf("safeguards missing")
	}
}

func TestConfirmHandoff_ChecksAccessAgain(t *testing.T) {
	revoked := grant("denied", nil)
	revoked.Access.Allowed = false
	for name, now := range map[string]*registryAccessResponse{"revoked": revoked, "bounded": grant("bounded", nil)} {
		t.Run(name, func(t *testing.T) {
			rec, resp, _, _ := confirmRun(t, now)
			if rec.Code != http.StatusForbidden || len(resp.Result) != 0 {
				t.Errorf("status = %d, body=%s, want 403 and no result", rec.Code, rec.Body)
			}
		})
	}
}

func TestHandleCheckConfirmation_ValidatesRequest(t *testing.T) {
	for name, extra := range map[string]string{
		"unknown engagement level": `"conversation_id":"conv-1","engagement_level":"anything"`,
		"unconfirmable level":      `"conversation_id":"conv-1","engagement_level":"consultancy"`,
		"long conversation id":     `"conversation_id":"` + strings.Repeat("c", 129) + `"`,
		"control characters":       `"conversation_id":"conv\u0000"`,
	} {
		t.Run(name, func(t *testing.T) {
			fc := &fakeConfirmationStore{}
			s := confirmationServer(nil, fc)
			rec := checkReq(s, vCaller, `{"agent_id":"`+vUUID+`",`+extra+`}`)
			if rec.Code != http.StatusBadRequest || fc.created != nil {
				t.Errorf("status = %d, created = %v, want 400 and no row", rec.Code, fc.created)
			}
		})
	}
}

func TestHandleCheckConfirmation_BoundedGrantParksNothing(t *testing.T) {
	fc := &fakeConfirmationStore{}
	s := confirmationServer(fakeAccessResolver{resp: grant("bounded", nil)}, fc)
	checkReq(s, vCaller, `{"agent_id":"`+vUUID+`","conversation_id":"conv-1"}`)
	if fc.created != nil {
		t.Errorf("created = %+v, want no row", fc.created)
	}
}

func TestHandleAgentEnabledSkills_BoundedGrant(t *testing.T) {
	s := interactServer(fakeAccessResolver{resp: grant("bounded", nil)}, &fakeQuestionStore{}, &fakeOutboxStore{})
	if rec := enabledSkillsPreview(s, vCaller, vUUID); rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}
}

func TestHandleSubmitAgentEvalRun_BoundedGrant(t *testing.T) {
	ar := allowedAccess("pick-me-some-music")
	ar.Access.Level = "bounded"
	jobs := &fakeAgentEvalJobs{}
	s := submitServer(fakeAccessResolver{resp: ar}, &fakeAgentEvalStore{evalMemberID: "member-1", memberFound: true}, jobs,
		fakeAgentEvalFixtures{docs: map[string]evals.EvalsDoc{"pick-me-some-music": oneCaseDoc()}, home: "plugin"})
	rec := httptest.NewRecorder()
	s.handleSubmitAgentEvalRun(rec, ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusForbidden || len(jobs.enqueued) != 0 {
		t.Errorf("status = %d, enqueued = %d, want 403 and none", rec.Code, len(jobs.enqueued))
	}
}

func TestForumMention_BoundedGrantGetsNoReply(t *testing.T) {
	a := forumsRegistryAdapter{resolver: fakeAccessResolver{resp: grant("bounded", nil)}}
	_, allowed, err := a.ResolveAccess(context.Background(), vSlug, vUUID, vCaller)
	if err != nil || allowed {
		t.Errorf("allowed = %v, err = %v, want no reply", allowed, err)
	}
}

func TestForumMention_FollowsApprovalAndRuntime(t *testing.T) {
	invoke := func(change func(*registryAgent)) (string, *fakePendingStore, *fakeRuntime) {
		ps, rt := &fakePendingStore{}, okRuntime()
		inv := forumsAgentInvoker{srv: &server{logger: discardLogger(), llm: nopLLM, pending: ps, runtime: rt}}
		agent := registryAgentToForums(grant("full", change).Agent)
		_, status, _, _ := inv.Invoke(context.Background(), agent, "c-uuid", vCaller, json.RawMessage(`{"query":"hi"}`), "")
		return status, ps, rt
	}
	if status, ps, rt := invoke(approvalGated); status != "pending_approval" || ps.parked == nil || rt.gotURL != "" {
		t.Errorf("gated: status = %q, parked = %+v", status, ps.parked)
	}
	if status, _, rt := invoke(onRuntime); status != "ok" || rt.gotURL != runtimeAgentsURL {
		t.Errorf("runtime: status = %q, url = %q", status, rt.gotURL)
	}

	// A refusal to queue is no run, so forums records none and says it was refused.
	inv := forumsAgentInvoker{srv: &server{logger: discardLogger(), pending: &fakePendingStore{parkErr: pending.ErrOwnerDeactivated}}}
	agent := registryAgentToForums(grant("full", approvalGated).Agent)
	_, status, _, ran := inv.Invoke(context.Background(), agent, "c-uuid", vCaller, json.RawMessage(`{"query":"hi"}`), "")
	if status != forums.StatusNotTakingRequests || ran {
		t.Errorf("not taking requests: status = %q, ran = %v", status, ran)
	}
}
