package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/outbox"
	"github.com/eyelock/collective/services/gateway/internal/questions"
)

// --- fakes for the interact slice -------------------------------------------

type fakeAccessResolver struct {
	resp *registryAccessResponse
	err  error
}

func (f fakeAccessResolver) ResolveAccess(_ context.Context, _, _, _ string) (*registryAccessResponse, error) {
	return f.resp, f.err
}

type capturedOutbox struct {
	id, collectiveID, eventType string
	payload                     []byte
}

type fakeOutboxStore struct {
	err    error
	events []capturedOutbox
}

func (f *fakeOutboxStore) InsertOutbox(_ context.Context, id, collectiveID, eventType string, payload []byte) error {
	if f.err != nil {
		return f.err
	}
	f.events = append(f.events, capturedOutbox{id, collectiveID, eventType, payload})
	return nil
}

func interactServer(reg accessResolver, q questions.Store, ob outbox.Store) *server {
	return &server{
		logger:        discardLogger(),
		collectives:   happyResolver(),
		registry:      reg,
		questions:     q,
		questionsDeps: questionsDepsFor(q),
		outbox:        ob,
		llm:           nopLLM, // never available → canned invocation path
	}
}

// allowedAccess builds an allow decision for a named agent (no system prompt →
// canned invocation).
func allowedAccess(name string) *registryAccessResponse {
	return &registryAccessResponse{
		Agent: registryAgent{
			ID:            "10000000-0000-0000-0000-000000000001",
			Name:          name,
			OwnerPartner:  "00000000-0000-0000-0000-000000000009",
			OwnerUsername: "kai",
		},
		Access: registryAccessDecision{Allowed: true, Level: "assistant"},
	}
}

func interact(s *server, partnerID, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handleInteract(rec, ctxReq(http.MethodPost, "/v1/interactions", body, partnerID, vSlug, nil))
	return rec
}

// --- validation + resolution branches ---------------------------------------

func TestHandleInteract_GuardBranches(t *testing.T) {
	body := func(level string) string {
		return `{"agent_id":"` + vUUID + `","engagement_level":"` + level + `","payload":{"query":"hi"}}`
	}

	t.Run("no caller identity → 500", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{}), "", body("assistant"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("caller id not a UUID → 400", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{}), "not-a-uuid", body("assistant"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		s := interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{})
		s.collectives = fakeResolver{err: errors.New("x")}
		rec := interact(s, vCaller, body("assistant"))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid JSON body → 400", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller, "{bad")
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing agent_id → 400", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller, `{"engagement_level":"assistant"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("agent_id not a UUID → 400", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller, `{"agent_id":"nope"}`)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid engagement_level → 400", func(t *testing.T) {
		rec := interact(interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller, body("chat"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("agent not found → 404", func(t *testing.T) {
		reg := fakeAccessResolver{err: errAgentNotFound}
		rec := interact(interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller, body("assistant"))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("registry unreachable → 502", func(t *testing.T) {
		reg := fakeAccessResolver{err: errors.New("connection refused")}
		rec := interact(interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller, body("assistant"))
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("status = %d, want 502", rec.Code)
		}
	})
}

// --- access denied -----------------------------------------------------------

func TestHandleInteract_DeniedEmitsDenialOutbox(t *testing.T) {
	reg := fakeAccessResolver{resp: &registryAccessResponse{
		Agent:  registryAgent{ID: vUUID, Name: "tell-me-a-secret"},
		Access: registryAccessDecision{Allowed: false, Reason: "no acl grant"},
	}}
	ob := &fakeOutboxStore{}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, ob), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{}}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
	if len(ob.events) != 1 || ob.events[0].eventType != "interaction.denied" {
		t.Errorf("expected one interaction.denied outbox event, got %+v", ob.events)
	}
}

// --- engagement-level routing ------------------------------------------------

func TestHandleInteract_ProbeRoutes(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	ob := &fakeOutboxStore{}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, ob), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"probe","payload":{"query":"a joke"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.EngagementLevel != "probe" || resp.Status != "ok" {
		t.Errorf("unexpected probe response: %s", rec.Body.String())
	}
	if len(ob.events) != 1 || ob.events[0].eventType != "interaction.executed" {
		t.Errorf("expected one interaction.executed event, got %+v", ob.events)
	}
}

func TestHandleInteract_QuestionRoutesToSubmission(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	q := &fakeQuestionStore{}
	rec := interact(interactServer(reg, q, &fakeOutboxStore{}), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"question","payload":{"question":"what's the best editor?"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.EngagementLevel != "question" || resp.QuestionID == "" {
		t.Errorf("expected question response with QuestionID, got %s", rec.Body.String())
	}
	if q.submitted == nil {
		t.Fatal("SubmitQuestion was not called")
	}
	// The target partner must be the agent owner (FR27 routing).
	if q.submitted.TargetPartner != "00000000-0000-0000-0000-000000000009" {
		t.Errorf("target_partner = %q, want agent owner", q.submitted.TargetPartner)
	}
	if q.submitted.AskerPartner != vCaller {
		t.Errorf("asker_partner = %q, want caller", q.submitted.AskerPartner)
	}
}

func TestHandleInteract_QuestionMissingTextRejected(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"question","payload":{}}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}
}

func TestHandleInteract_QuestionSubmissionErrorIs500(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	q := &fakeQuestionStore{submitErr: errors.New("boom")}
	rec := interact(interactServer(reg, q, &fakeOutboxStore{}), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"question","payload":{"question":"hi?"}}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleInteract_AssistantWrapsSafeguards(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"query":"hi"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != "ok" {
		t.Fatalf("invocation status = %q, want ok", resp.Status)
	}
	// FR35/36/37 — assistant replies must carry the safeguard wrapper.
	if resp.Safeguards == nil {
		t.Fatal("assistant response must include safeguards")
	}
	if resp.Safeguards.SourceAttribution.Agent != "tell-me-a-joke" {
		t.Errorf("safeguard attribution wrong: %+v", resp.Safeguards.SourceAttribution)
	}
}

func TestHandleInteract_AssistantUnknownAgentNoSafeguards(t *testing.T) {
	// An unknown agent yields invocationStatus="error"; safeguards are only
	// attached when status=="ok", so the wrapper must be absent.
	reg := fakeAccessResolver{resp: allowedAccess("no-such-agent")}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"query":"hi"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Status != "error" {
		t.Errorf("status = %q, want error (unknown agent)", resp.Status)
	}
	if resp.Safeguards != nil {
		t.Error("non-ok invocation must not carry safeguards")
	}
}

func TestHandleInteract_OutboxFailureIs500(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	ob := &fakeOutboxStore{err: errors.New("db down")}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, ob), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"query":"hi"}}`)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// ADR-0094 — attribution: cost follows the CALLER. A partner-owned agent
// stamps its owner; a collective-owned agent (no owner) stamps the calling
// partner. Pure unit test of the load-bearing rule.
func TestAttributedOwner(t *testing.T) {
	const caller = "00000000-0000-0000-0000-0000000000ca"
	cases := []struct {
		name  string
		agent registryAgent
		want  string
	}{
		{"partner agent → its owner", registryAgent{OwnerScope: "partner", OwnerPartner: "owner-1"}, "owner-1"},
		{"collective agent → the caller", registryAgent{OwnerScope: "collective", OwnerPartner: ""}, caller},
		{"empty owner (defensive) → the caller", registryAgent{OwnerScope: "", OwnerPartner: ""}, caller},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := attributedOwner(c.agent, caller); got != c.want {
				t.Errorf("attributedOwner = %q, want %q", got, c.want)
			}
		})
	}
}

// ADR-0094 — the interaction row for a collective agent carries the CALLING
// partner as owner_partner (so the per-(user,agent) usage projection stays
// meaningful without a sentinel id).
func TestHandleInteract_CollectiveAgentStampsCallerAsOwner(t *testing.T) {
	resp := allowedAccess("concierge")
	resp.Agent.OwnerScope = "collective"
	resp.Agent.OwnerPartner = "" // no partner owner
	reg := fakeAccessResolver{resp: resp}
	ob := &fakeOutboxStore{}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, ob), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"query":"hi"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if len(ob.events) != 1 {
		t.Fatalf("expected one outbox event, got %d", len(ob.events))
	}
	var payload map[string]any
	if err := json.Unmarshal(ob.events[0].payload, &payload); err != nil {
		t.Fatalf("payload unmarshal: %v", err)
	}
	if got := payload["owner_partner"]; got != vCaller {
		t.Errorf("owner_partner = %v, want the caller %q", got, vCaller)
	}
}

// ADR-0094 — a collective-owned agent is approval-exempt: even with
// requires_approval set, the FR31 gate (ADR-0054) does not park it (no owner to
// step in). It runs synchronously and returns 200, not 202.
func TestHandleInteract_CollectiveAgentApprovalExempt(t *testing.T) {
	resp := allowedAccess("concierge")
	resp.Agent.OwnerScope = "collective"
	resp.Agent.OwnerPartner = ""
	resp.Agent.RequiresApproval = true // would park for a partner agent
	reg := fakeAccessResolver{resp: resp}
	ob := &fakeOutboxStore{}
	// No s.pending wired — if the gate tried to park, the test would panic;
	// the exemption keeps it on the synchronous path.
	rec := interact(interactServer(reg, &fakeQuestionStore{}, ob), vCaller,
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","payload":{"query":"hi"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (ran synchronously, not parked)", rec.Code)
	}
	var r apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &r)
	if r.Status == "pending_approval" {
		t.Errorf("collective agent must not be parked for approval")
	}
	if len(ob.events) != 1 || ob.events[0].eventType != "interaction.executed" {
		t.Errorf("expected one interaction.executed event, got %+v", ob.events)
	}
}

func TestHandleInteract_DefaultsToAssistantWhenLevelOmitted(t *testing.T) {
	reg := fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")}
	rec := interact(interactServer(reg, &fakeQuestionStore{}, &fakeOutboxStore{}), vCaller,
		`{"agent_id":"`+vUUID+`","payload":{"query":"hi"}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var resp apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.EngagementLevel != "assistant" {
		t.Errorf("omitted level should default to assistant, got %q", resp.EngagementLevel)
	}
}
