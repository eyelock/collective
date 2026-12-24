package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

const (
	setupOwner  = "00000000-0000-0000-0000-000000000009"
	setupNoWord = "This agent is not set up yet."
)

// configWords are the words that would tell a caller what is missing.
var configWords = []string{"prompt", "key", "model", "anthropic", "openai", "settings", "admin", "credential"}

func setupAgent(prompt, scope string) *registryAccessResponse {
	ar := allowedAccess("release-notes")
	ar.Agent.OwnerPartner = setupOwner
	ar.Agent.SystemPrompt = prompt
	ar.Agent.OwnerScope = scope
	if scope == "collective" {
		ar.Agent.OwnerPartner, ar.Agent.OwnerUsername = "", ""
	}
	return ar
}

// assertNotSetUp checks a non-owner's whole response body: the generic
// sentence, and no word of configuration detail anywhere in it.
func assertNotSetUp(t *testing.T, body []byte) {
	t.Helper()
	var resp struct {
		Status string          `json:"status"`
		Reason string          `json:"reason"`
		Result json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "error" || resp.Reason != setupNoWord || string(resp.Result) != `{"error":"`+setupNoWord+`"}` {
		t.Errorf("response = %s, want status error with only %q", body, setupNoWord)
	}
	for _, word := range configWords {
		if strings.Contains(strings.ToLower(string(body)), word) {
			t.Errorf("response to a non-owner mentions %q: %s", word, body)
		}
	}
}

func TestHandleInteract_AgentNotSetUp(t *testing.T) {
	ask := `{"agent_id":"` + vUUID + `","engagement_level":"assistant","payload":{"query":"hi"}}`
	keyed := &LLMClient{APIKey: "platform-key"}
	pinned := func(ar *registryAccessResponse) *registryAccessResponse {
		ar.Agent.PreferredVendor = "openai"
		return ar
	}

	cases := []struct {
		name   string
		access *registryAccessResponse
		llm    *LLMClient
		caller string
		admin  bool
		want   []string // in the owner's reason; nil → the generic sentence
		not    []string
	}{
		{name: "owner, no prompt", access: setupAgent("", ""), llm: keyed, caller: setupOwner,
			want: []string{"no system prompt", "agent's page, under System prompt"}, not: []string{"model key"}},
		{name: "owner, no key", access: setupAgent("be useful", ""), llm: nopLLM, caller: setupOwner,
			want: []string{"no anthropic model key", "Settings, under Your API keys", "Admin, under Credentials"}, not: []string{"system prompt"}},
		{name: "owner, pinned vendor without a key", access: pinned(setupAgent("be useful", "")), llm: keyed, caller: setupOwner,
			want: []string{"no openai model key"}},
		{name: "owner, neither", access: setupAgent("", ""), llm: nopLLM, caller: setupOwner,
			want: []string{"no system prompt", "no anthropic model key"}},
		{name: "another member, no prompt", access: setupAgent("", ""), llm: keyed, caller: vCaller},
		{name: "another member, no key", access: setupAgent("be useful", ""), llm: nopLLM, caller: vCaller},
		{name: "another member, pinned vendor without a key", access: pinned(setupAgent("be useful", "")), llm: keyed, caller: vCaller},
		{name: "an admin does not own a member's agent", access: setupAgent("", ""), llm: keyed, caller: vCaller, admin: true},
		{name: "collective agent, admin, no prompt", access: setupAgent("", "collective"), llm: keyed, caller: vCaller, admin: true,
			want: []string{"agent's page in Admin, under System prompt"}},
		{name: "collective agent, admin, no key", access: setupAgent("be useful", "collective"), llm: nopLLM, caller: vCaller, admin: true,
			want: []string{"Add a collective key in Admin, under Credentials."}, not: []string{"Your API keys"}},
		{name: "collective agent, member", access: setupAgent("", "collective"), llm: nopLLM, caller: vCaller},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			s := interactServer(fakeAccessResolver{resp: c.access}, &fakeQuestionStore{}, &fakeOutboxStore{})
			s.llm = c.llm
			s.perms = &fakePerms{allow: c.admin}
			rec := interact(s, c.caller, ask)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d: %s", rec.Code, rec.Body)
			}
			if c.want == nil {
				assertNotSetUp(t, rec.Body.Bytes())
				return
			}
			var resp apitypes.InteractResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
				t.Fatal(err)
			}
			for _, w := range c.want {
				if !strings.Contains(resp.Reason, w) {
					t.Errorf("reason = %q, want it to contain %q", resp.Reason, w)
				}
			}
			for _, w := range c.not {
				if strings.Contains(resp.Reason, w) {
					t.Errorf("reason = %q, want no %q", resp.Reason, w)
				}
			}
		})
	}

	t.Run("a failed permission check reads as not the admin", func(t *testing.T) {
		s := interactServer(fakeAccessResolver{resp: setupAgent("", "collective")}, &fakeQuestionStore{}, &fakeOutboxStore{})
		s.perms = &fakePerms{allow: true, err: errTest}
		assertNotSetUp(t, interact(s, vCaller, ask).Body.Bytes())
	})
}

// An agent that is set up and fails anyway keeps its own failure: no reason, so
// a surface shows its outage message rather than "not set up".
func TestHandleInteract_OutageIsNotASetupGap(t *testing.T) {
	down := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"down"}}`))
	}))
	defer down.Close()
	llm := NewLLMClient("platform-key", defaultModel)
	llm.providers[anthropicVendor] = newAnthropicProvider(down.URL, down.Client())

	s := interactServer(fakeAccessResolver{resp: setupAgent("be useful", "")}, &fakeQuestionStore{}, &fakeOutboxStore{})
	s.llm = llm
	rec := interact(s, setupOwner, `{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"query":"hi"}}`)

	var resp apitypes.InteractResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "error" || resp.Reason != "" {
		t.Errorf("response = %s, want status error with no reason", rec.Body)
	}
}

func TestHandleInteract_ProbeSaysOnlyNotSetUp(t *testing.T) {
	s := interactServer(fakeAccessResolver{resp: setupAgent("", "")}, &fakeQuestionStore{}, &fakeOutboxStore{})
	rec := interact(s, vCaller, `{"agent_id":"`+vUUID+`","engagement_level":"probe","payload":{"query":"hi"}}`)
	if !strings.Contains(rec.Body.String(), setupNoWord) || strings.Contains(rec.Body.String(), "runtime") || strings.Contains(rec.Body.String(), "instructions") {
		t.Errorf("probe response = %s", rec.Body)
	}
}

// The requester of a confirmed hand-off is not the agent's owner.
func TestConfirmHandoff_AgentNotSetUp(t *testing.T) {
	snapshot, err := json.Marshal(setupAgent("", "").Agent)
	if err != nil {
		t.Fatal(err)
	}
	s := confirmationServer(fakeAccessResolver{resp: setupAgent("", "")}, &fakeConfirmationStore{confirmN: 1})
	s.outbox = &fakeOutboxStore{}
	rec := httptest.NewRecorder()
	s.confirmHandoff(context.Background(), rec, "c-uuid", vSlug, confirmationRecord{
		ID: vUUID, RequesterPartner: vCaller, AgentSnapshot: snapshot,
		EngagementLevel: "assistant", RequestPayload: json.RawMessage(`{"query":"hi"}`),
	})
	assertNotSetUp(t, rec.Body.Bytes())
}

func TestExplainSetupGap_PartnerRuntimeAgentIsLeftAlone(t *testing.T) {
	agent := setupAgent("", "").Agent
	agent.RuntimeURL = "https://runtime.example"
	in := json.RawMessage(`{"error":"down"}`)
	s := interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{})
	result, reason := s.explainSetupGap(context.Background(), agent, "c-uuid", vSlug, setupOwner, &resolvedLLM{}, in, "error")
	if reason != "" || string(result) != string(in) {
		t.Errorf("reason = %q, result = %s, want the result untouched", reason, result)
	}
}

// An approved interaction's result goes to the caller, not the approving owner.
func TestInvokeForApproval_AgentNotSetUp(t *testing.T) {
	s := approvalServer(&fakePendingStore{})
	agent := setupAgent("", "").Agent
	result, status, _, _ := s.invokeForApproval(context.Background(), "c-uuid", vSlug,
		pending.Record{CallerPartner: vCaller, EngagementLevel: "assistant", RequestPayload: json.RawMessage(`{"query":"hi"}`)},
		agent, vUUID)
	if status != "error" || string(result) != `{"error":"`+setupNoWord+`"}` {
		t.Errorf("status = %q, result = %s", status, result)
	}
}
