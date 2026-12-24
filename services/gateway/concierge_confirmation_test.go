package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeConfirmationStore is the unit-test double for the ADR-0168 discovery
// consent gate seam.
type fakeConfirmationStore struct {
	active    *confirmationRecord
	activeErr error

	created   *confirmationInsert
	createErr error

	rec     *confirmationRecord
	loadErr error

	confirmN   int64
	confirmErr error
	declineN   int64
	declineErr error
}

func (f *fakeConfirmationStore) FindActive(_ context.Context, _, _, _, _ string) (*confirmationRecord, error) {
	return f.active, f.activeErr
}
func (f *fakeConfirmationStore) Create(_ context.Context, ins confirmationInsert) error {
	f.created = &ins
	return f.createErr
}
func (f *fakeConfirmationStore) LoadForDecision(_ context.Context, _, _ string) (*confirmationRecord, error) {
	return f.rec, f.loadErr
}
func (f *fakeConfirmationStore) Confirm(_ context.Context, _, _, _ string) (int64, error) {
	return f.confirmN, f.confirmErr
}
func (f *fakeConfirmationStore) Decline(_ context.Context, _, _, _ string) (int64, error) {
	return f.declineN, f.declineErr
}

// confirmationServer defaults to a full grant on another partner's agent when a
// test does not care what the registry says.
func confirmationServer(reg accessResolver, cs confirmationStore) *server {
	if reg == nil {
		reg = fakeAccessResolver{resp: ownedAccess("99999999-9999-9999-9999-999999999999", "partner")}
	}
	return &server{
		logger:        discardLogger(),
		collectives:   happyResolver(),
		registry:      reg,
		confirmations: cs,
		llm:           nopLLM,
	}
}

func ownedAccess(ownerPartner, ownerScope string) *registryAccessResponse {
	return &registryAccessResponse{
		Access: registryAccessDecision{Allowed: true},
		Agent: registryAgent{
			ID:            vUUID,
			Name:          "tell-me-a-joke",
			Description:   "tells a joke on request",
			OwnerScope:    ownerScope,
			OwnerPartner:  ownerPartner,
			OwnerUsername: "kai",
			ResponseField: "joke",
		},
	}
}

func checkReq(s *server, partnerID string, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/concierge/confirmations", body, partnerID, vSlug, nil)
	s.handleCheckConfirmation(rec, r)
	return rec
}

func TestHandleCheckConfirmation_SelfOwnedSkipsGate(t *testing.T) {
	reg := fakeAccessResolver{resp: ownedAccess(vCaller, "partner")}
	rec := checkReq(confirmationServer(reg, &fakeConfirmationStore{}), vCaller, `{"agent_id":"`+vUUID+`","conversation_id":"conv-1"}`)

	var resp ConfirmationCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.NeedsConfirmation {
		t.Errorf("self-owned agent should skip the gate, got needs_confirmation=true")
	}
}

func TestHandleCheckConfirmation_CollectiveOwnedSkipsGate(t *testing.T) {
	reg := fakeAccessResolver{resp: ownedAccess("", "collective")}
	rec := checkReq(confirmationServer(reg, &fakeConfirmationStore{}), vCaller, `{"agent_id":"`+vUUID+`","conversation_id":"conv-1"}`)

	var resp ConfirmationCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.NeedsConfirmation {
		t.Errorf("collective-owned agent should skip the gate (ADR-0094 exemption), got needs_confirmation=true")
	}
}

func TestHandleCheckConfirmation_StrangerAgentParksPending(t *testing.T) {
	otherOwner := "99999999-9999-9999-9999-999999999999"
	reg := fakeAccessResolver{resp: ownedAccess(otherOwner, "partner")}
	fc := &fakeConfirmationStore{}
	rec := checkReq(confirmationServer(reg, fc), vCaller, `{"agent_id":"`+vUUID+`","conversation_id":"conv-1","payload":{"question":"tell me a joke"}}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp ConfirmationCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.NeedsConfirmation || resp.ConfirmationID == "" {
		t.Fatalf("stranger's agent should need confirmation, got %+v", resp)
	}
	if resp.AgentName != "tell-me-a-joke" || resp.AgentOwnerUsername != "kai" {
		t.Errorf("card fields wrong: %+v", resp)
	}
	if fc.created == nil || fc.created.RequesterPartner != vCaller || fc.created.AgentOwnerUsername != "kai" {
		t.Fatalf("expected a pending row parked, got %+v", fc.created)
	}
}

func TestHandleCheckConfirmation_AlreadyConfirmedSkipsGate(t *testing.T) {
	otherOwner := "99999999-9999-9999-9999-999999999999"
	reg := fakeAccessResolver{resp: ownedAccess(otherOwner, "partner")}
	fc := &fakeConfirmationStore{active: &confirmationRecord{ID: "x", Status: "confirmed"}}
	rec := checkReq(confirmationServer(reg, fc), vCaller, `{"agent_id":"`+vUUID+`","conversation_id":"conv-1"}`)

	var resp ConfirmationCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.NeedsConfirmation {
		t.Errorf("already-confirmed hand-off should not re-gate, got needs_confirmation=true")
	}
	if fc.created != nil {
		t.Error("should not park a new row when already confirmed")
	}
}

func TestHandleCheckConfirmation_DeniedAccessSkipsGate(t *testing.T) {
	reg := fakeAccessResolver{resp: &registryAccessResponse{Access: registryAccessDecision{Allowed: false, Reason: "blocked"}}}
	rec := checkReq(confirmationServer(reg, &fakeConfirmationStore{}), vCaller, `{"agent_id":"`+vUUID+`","conversation_id":"conv-1"}`)

	var resp ConfirmationCheckResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.NeedsConfirmation {
		t.Error("a denied agent should let /v1/interactions 403 normally, not gate on consent")
	}
}

func decideReq(s *server, partnerID, id, verb string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/concierge/confirmations/"+id+"/"+verb, "", partnerID, vSlug, map[string]string{"id": id})
	if verb == "decline" {
		s.handleDeclineHandoff(rec, r)
	} else {
		s.handleConfirmHandoff(rec, r)
	}
	return rec
}

func TestDecideHandoff_GuardBranches(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"

	t.Run("not requester → 404 silent", func(t *testing.T) {
		fc := &fakeConfirmationStore{rec: &confirmationRecord{ID: id, RequesterPartner: "other", Status: "pending"}}
		rec := decideReq(confirmationServer(nil, fc), vCaller, id, "confirm")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("already decided → 409", func(t *testing.T) {
		fc := &fakeConfirmationStore{rec: &confirmationRecord{ID: id, RequesterPartner: vCaller, Status: "declined"}}
		rec := decideReq(confirmationServer(nil, fc), vCaller, id, "confirm")
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("not found or expired → 404", func(t *testing.T) {
		fc := &fakeConfirmationStore{rec: nil}
		rec := decideReq(confirmationServer(nil, fc), vCaller, id, "confirm")
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestDeclineHandoff_HappyPath(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fc := &fakeConfirmationStore{
		rec:      &confirmationRecord{ID: id, RequesterPartner: vCaller, AgentName: "tell-me-a-joke", AgentOwnerUsername: "kai", Status: "pending"},
		declineN: 1,
	}
	rec := decideReq(confirmationServer(nil, fc), vCaller, id, "decline")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	var resp ConfirmationDecisionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "declined" {
		t.Errorf("status = %q, want declined", resp.Status)
	}
}

func TestConfirmHandoff_HappyPath(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	snapshot := jokeSnapshot(t)
	fc := &fakeConfirmationStore{
		rec: &confirmationRecord{
			ID: id, RequesterPartner: vCaller, AgentName: "tell-me-a-joke", AgentOwnerUsername: "kai",
			Status: "pending", EngagementLevel: "assistant", RequestPayload: json.RawMessage(`{"question":"tell me a joke"}`),
			AgentSnapshot: snapshot,
		},
		confirmN: 1,
	}
	s := confirmationServer(nil, fc)
	s.outbox = &fakeOutboxStore{}
	rec := decideReq(s, vCaller, id, "confirm")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
	var resp ConfirmationDecisionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.Status != "ok" {
		t.Errorf("status = %q, want ok (canned invocation), body=%s", resp.Status, rec.Body.String())
	}
	if !strings.Contains(string(resp.Result), "joke") {
		t.Errorf("expected a canned joke result, got %s", resp.Result)
	}
}

func TestConfirmHandoff_LostRaceReturns409(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	fc := &fakeConfirmationStore{
		rec:      &confirmationRecord{ID: id, RequesterPartner: vCaller, Status: "pending", AgentSnapshot: jokeSnapshot(t)},
		confirmN: 0, // lost the race
	}
	rec := decideReq(confirmationServer(nil, fc), vCaller, id, "confirm")
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409", rec.Code)
	}
}

func TestConfirmHandoff_RecordsUsageOncePerModelCall(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	answer := &LLMResponse{Text: "done", Tokens: LLMTokenUsage{Input: 20, Output: 5, Total: 25}}

	for _, tc := range []struct {
		name   string
		script []*LLMResponse
		tools  bool
	}{
		{name: "single call", script: []*LLMResponse{answer}},
		{name: "tool loop", script: []*LLMResponse{toolUse("t1"), toolUse("t2"), answer}, tools: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prov := &scriptedProvider{vendor: "anthropic", script: tc.script}
			var ts *toolSet
			if tc.tools {
				n := 0
				ts = echoTools(&n, 5)
			}
			llm, _ := loopAgentSetup(t, prov, ts)
			llm.APIKey = "k"
			snapshot, err := json.Marshal(registryAgent{ID: vUUID, Name: "x", SystemPrompt: "p", OwnerPartner: "other"})
			if err != nil {
				t.Fatal(err)
			}
			s := confirmationServer(nil, &fakeConfirmationStore{
				rec: &confirmationRecord{
					ID: id, RequesterPartner: vCaller, Status: "pending", EngagementLevel: "assistant",
					RequestPayload: json.RawMessage(`{"query":"hi"}`), AgentSnapshot: snapshot,
				},
				confirmN: 1,
			})
			s.llm = llm
			ob := &fakeOutboxStore{}
			s.outbox = ob

			if rec := decideReq(s, vCaller, id, "confirm"); rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
			}
			if len(prov.reqs) != len(tc.script) {
				t.Fatalf("model calls = %d, want %d", len(prov.reqs), len(tc.script))
			}
			usage := 0
			for _, e := range ob.events {
				if e.eventType == "llm.usage" {
					usage++
				}
			}
			if usage != len(tc.script) {
				t.Errorf("llm.usage events = %d, want %d", usage, len(tc.script))
			}
		})
	}
}
