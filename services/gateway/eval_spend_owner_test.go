package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Who is billed for eval spend (ADR-0156 §4): the usage record of a run a member
// starts names that member as its owner. The cost split reads a record with no
// owner as collective overhead, shared between members by default.

// usageOwners returns owner_partner of every llm.usage event written.
func usageOwners(t *testing.T, ob any) []string {
	t.Helper()
	var owners []string
	for _, ev := range ob.(*fakeOutboxStore).events {
		if ev.eventType != "llm.usage" {
			continue
		}
		var p struct {
			Caller string `json:"caller_partner"`
			Owner  string `json:"owner_partner"`
		}
		if err := json.Unmarshal(ev.payload, &p); err != nil {
			t.Fatalf("decode llm.usage: %v", err)
		}
		if p.Caller != vCaller {
			t.Errorf("caller_partner = %q, want %q", p.Caller, vCaller)
		}
		owners = append(owners, p.Owner)
	}
	if len(owners) == 0 {
		t.Fatal("no llm.usage event written")
	}
	return owners
}

func assertOwners(t *testing.T, ob any, want string) {
	t.Helper()
	for i, got := range usageOwners(t, ob) {
		if got != want {
			t.Errorf("usage record %d: owner_partner = %q, want %q", i, got, want)
		}
	}
}

func answeringModel(t *testing.T) *LLMClient {
	return evalModel(t, func(evalModelCall) bool { return false })
}

func ownerTestSkill() fakeEvalLoader {
	return fakeEvalLoader{ok: true, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: failSkillBody, RuntimeMode: "sovereign",
		Frontmatter: json.RawMessage(`{"description":"greets people"}`),
		Evals:       json.RawMessage(failSuite), ContentHash: failTestHash,
	}}
}

func TestEvalSpendOwner_BronzeRun(t *testing.T) {
	s := bronzeServer(ownerTestSkill(), nil, answeringModel(t), fakeCap{allowed: true})
	rec := httptest.NewRecorder()
	s.handleSkillBronze(rec, withCode(s, bronzeReq(vUUID), "tier=bronze"))
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	assertOwners(t, s.outbox, vCaller)
}

// A Silver run names its starter on every call, trigger calls included. Gold and
// routing sweeps keep their own rules (ADR-0146, ADR-0159) and name nobody.
func TestEvalSpendOwner_SilverWorkerByRunKind(t *testing.T) {
	for kind, want := range map[string]string{"": vCaller, "silver": vCaller, "gold": "", "routing": ""} {
		t.Run("kind="+kind, func(t *testing.T) {
			s := silverServer(&fakeSilverStore{evals: json.RawMessage(failSuite), evalsOK: true}, &fakeEvalJobs{})
			s.llm = answeringModel(t)
			s.evalLoader = ownerTestSkill()
			s.routingCandidates = &fakeRoutingCandidateStore{sweepTotal: 1, stateFound: true}
			s.gold = &fakeGoldStore{}
			if err := s.runSilver(context.Background(), SilverEvalArgs{
				RunID: "run-1", SkillID: vUUID, CollectiveID: "c-uuid", CollectiveSlug: vSlug,
				CallerID: vCaller, AppliedThreshold: 0.4, RunKind: kind,
			}); err != nil {
				t.Fatalf("runSilver: %v", err)
			}
			assertOwners(t, s.outbox, want)
		})
	}
}

func TestEvalSpendOwner_AgentRunGrading(t *testing.T) {
	s := &server{logger: quietLogger(), llm: answeringModel(t), outbox: &fakeOutboxStore{}}
	harness := registryAgent{Name: "agent-eval-judge", SystemPrompt: agentEvalHarnessPrompt, ResponseField: "answer"}
	s.runJudgeCall(context.Background(), AgentEvalArgs{CollectiveID: "c-uuid", CallerID: vCaller, AgentID: vUUID},
		harness, s.resolveLLM(context.Background(), harness, "c-uuid", vCaller, ""), "grade this")
	assertOwners(t, s.outbox, vCaller)
}

// Drafting calls are not eval runs, so their records are unchanged.
func TestEvalSpendOwner_DraftingCallNamesNobody(t *testing.T) {
	s := silverServer(&fakeSilverStore{}, &fakeEvalJobs{})
	s.llm = answeringModel(t)
	s.evalLoader = ownerTestSkill()
	rec := httptest.NewRecorder()
	s.handleSuggestEvals(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/suggest", "", vUUID))
	assertOwners(t, s.outbox, "")
}
