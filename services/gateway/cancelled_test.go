package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/discussion"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

// leavingProvider answers from its script, then holds the next call until the
// request is cancelled, as a slow model does when the caller leaves.
type leavingProvider struct {
	scriptedProvider
	held chan struct{}
}

func (p *leavingProvider) Complete(ctx context.Context, r LLMRequest) (*LLMResponse, error) {
	if len(p.reqs) < len(p.script) {
		return p.scriptedProvider.Complete(ctx, r)
	}
	close(p.held)
	<-ctx.Done()
	return nil, ctx.Err()
}

// liveOutbox refuses a write on a finished context, as the database does.
type liveOutbox struct{ fakeOutboxStore }

func (o *liveOutbox) InsertOutbox(ctx context.Context, id, collectiveID, eventType string, payload []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return o.fakeOutboxStore.InsertOutbox(ctx, id, collectiveID, eventType, payload)
}

// leaveDuringRun serves one interaction over HTTP, drops the client once the
// provider holds a call, and returns the events written.
func leaveDuringRun(t *testing.T, script []*LLMResponse) []capturedOutbox {
	t.Helper()
	prov := &leavingProvider{scriptedProvider: scriptedProvider{vendor: "anthropic", script: script}, held: make(chan struct{})}
	runs := 0
	llm, _ := loopAgentSetup(t, prov, echoTools(&runs, 5))
	llm.APIKey = "k"

	access := allowedAccess("helper")
	access.Agent.SystemPrompt = "be helpful"
	ob := &liveOutbox{}
	s := interactServer(fakeAccessResolver{resp: access}, &fakeQuestionStore{}, ob)
	s.llm = llm

	leaveDuringRequest(t, prov.held, `{"agent_id":"`+vUUID+`","payload":{"query":"hi"}}`, func(w http.ResponseWriter, r *http.Request) {
		s.handleInteract(w, r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", vUsername)))
	})
	return ob.events
}

// leaveDuringRequest posts body to handler over HTTP, drops the client once
// held is closed, and waits for the handler to finish.
func leaveDuringRequest(t *testing.T, held <-chan struct{}, body string, handler http.HandlerFunc) {
	t.Helper()
	served := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer close(served)
		handler(w, r)
	}))
	defer srv.Close()

	ctx, leave := context.WithCancel(context.Background())
	defer leave()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL,
		strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	gone := make(chan error, 1)
	go func() {
		resp, err := http.DefaultClient.Do(req)
		if err == nil {
			_ = resp.Body.Close()
		}
		gone <- err
	}()

	wait := func(c <-chan struct{}, what string) {
		t.Helper()
		select {
		case <-c:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %s", what)
		}
	}
	wait(held, "the model call")
	leave()
	wait(served, "the handler")
	if err := <-gone; !errors.Is(err, context.Canceled) {
		t.Fatalf("client error = %v, want cancelled", err)
	}
}

type cancelledRecord struct {
	Status   string `json:"status"`
	Response struct {
		Error  string        `json:"error"`
		Tokens LLMTokenUsage `json:"tokens"`
		Calls  []any         `json:"calls"`
	} `json:"response_payload"`
}

func readRecord(t *testing.T, e capturedOutbox) cancelledRecord {
	t.Helper()
	if e.eventType != "interaction.executed" {
		t.Fatalf("event type = %q, want interaction.executed", e.eventType)
	}
	var rec cancelledRecord
	if err := json.Unmarshal(e.payload, &rec); err != nil {
		t.Fatal(err)
	}
	return rec
}

func TestHandleInteract_CallerLeavesPartWayThroughARun(t *testing.T) {
	events := leaveDuringRun(t, []*LLMResponse{toolUse("t1"), toolUse("t2")})
	if len(events) != 3 {
		t.Fatalf("events = %d, want the record and one usage row per finished call", len(events))
	}
	rec := readRecord(t, events[0])
	if rec.Status != statusCancelled || rec.Response.Error == "" {
		t.Errorf("status = %q, error = %q, want a cancelled record", rec.Status, rec.Response.Error)
	}
	if rec.Response.Tokens.Input != 20 || rec.Response.Tokens.Output != 4 || len(rec.Response.Calls) != 2 {
		t.Errorf("tokens = %+v over %d calls, want the two finished calls", rec.Response.Tokens, len(rec.Response.Calls))
	}
	for _, e := range events[1:] {
		var p struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
		}
		if err := json.Unmarshal(e.payload, &p); err != nil {
			t.Fatal(err)
		}
		if e.eventType != "llm.usage" || p.Input != 10 || p.Output != 2 {
			t.Errorf("%s with %+v, want llm.usage with 10 in and 2 out", e.eventType, p)
		}
	}
}

func TestHandleInteract_CallerLeavesDuringTheFirstCall(t *testing.T) {
	events := leaveDuringRun(t, nil)
	if len(events) != 1 {
		t.Fatalf("events = %d, want the record alone: no token counts arrived", len(events))
	}
	if rec := readRecord(t, events[0]); rec.Status != statusCancelled || len(rec.Response.Calls) != 0 {
		t.Errorf("status = %q with %d calls, want cancelled with none", rec.Status, len(rec.Response.Calls))
	}
}

func TestRunAgent_CallerLeavesAPartnerRuntime(t *testing.T) {
	ctx, leave := context.WithCancel(context.Background())
	leave()
	s := &server{logger: discardLogger(), runtime: &fakeRuntime{status: "error", err: context.Canceled}}
	got := s.runAgent(ctx, agentRun{Agent: registryAgent{Name: "r", RuntimeURL: "https://partner.example"}})
	if got.Status != statusCancelled || got.Usage != nil {
		t.Errorf("status = %q, usage = %v, want cancelled with no usage", got.Status, got.Usage)
	}
}

func TestCallerLeft_NotOnADeadline(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancel()
	if callerLeft(ctx) {
		t.Error("a run that ran out of time is not one the caller left")
	}
}

func TestConfirmHandoff_CallerLeavesDuringTheRun(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	prov := &leavingProvider{held: make(chan struct{})}
	prov.vendor = "anthropic"
	llm, _ := loopAgentSetup(t, prov, nil)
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
	ob := &liveOutbox{}
	s.outbox = ob

	r := ctxReq(http.MethodPost, "/v1/concierge/confirmations/"+id+"/confirm", "", vCaller, vSlug, map[string]string{"id": id})
	ctx, leave := context.WithCancel(r.Context())
	defer leave()
	go func() {
		<-prov.held
		leave()
	}()
	s.handleConfirmHandoff(httptest.NewRecorder(), r.WithContext(ctx))

	if len(ob.events) != 1 {
		t.Fatalf("events = %d, want the record", len(ob.events))
	}
	if rec := readRecord(t, ob.events[0]); rec.Status != statusCancelled {
		t.Errorf("status = %q, want cancelled", rec.Status)
	}
}

// livePendingStore refuses a transition on a finished context, as the database
// does.
type livePendingStore struct{ fakePendingStore }

func (p *livePendingStore) Approve(ctx context.Context, collectiveID, id, decidedBy, resultOutboxID string, payload []byte) (int64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	return p.fakePendingStore.Approve(ctx, collectiveID, id, decidedBy, resultOutboxID, payload)
}

// checkFinishedCalls checks the usage rows of the two model calls that finished.
func checkFinishedCalls(t *testing.T, events []capturedOutbox) {
	t.Helper()
	if len(events) != 2 {
		t.Fatalf("usage rows = %d, want one per finished call", len(events))
	}
	for _, e := range events {
		var p struct {
			Input  int `json:"input_tokens"`
			Output int `json:"output_tokens"`
		}
		if err := json.Unmarshal(e.payload, &p); err != nil {
			t.Fatal(err)
		}
		if e.eventType != "llm.usage" || p.Input != 10 || p.Output != 2 {
			t.Errorf("%s with %+v, want llm.usage with 10 in and 2 out", e.eventType, p)
		}
	}
}

// heldToolLoop is a model that makes two tool calls and then holds the third.
func heldToolLoop(t *testing.T) (*leavingProvider, *LLMClient) {
	t.Helper()
	prov := &leavingProvider{
		scriptedProvider: scriptedProvider{vendor: "anthropic", script: []*LLMResponse{toolUse("t1"), toolUse("t2")}},
		held:             make(chan struct{}),
	}
	runs := 0
	llm, _ := loopAgentSetup(t, prov, echoTools(&runs, 5))
	llm.APIKey = "k"
	return prov, llm
}

func TestApproveInteraction_OwnerLeavesPartWayThroughTheRun(t *testing.T) {
	const id = "44444444-4444-4444-4444-444444444444"
	prov, llm := heldToolLoop(t)
	snapshot, err := json.Marshal(registryAgent{ID: vUUID, Name: "x", SystemPrompt: "p", OwnerPartner: vCaller})
	if err != nil {
		t.Fatal(err)
	}
	store := &livePendingStore{fakePendingStore{approveN: 1, rec: pending.Record{
		ID: id, OwnerPartner: vCaller, CallerPartner: "33333333-3333-3333-3333-333333333333",
		Status: "pending_approval", EngagementLevel: "assistant",
		RequestPayload: []byte(`{"query":"hi"}`), AgentSnapshot: snapshot,
	}}}
	s := approvalServer(store)
	s.llm = llm
	ob := &liveOutbox{}
	s.outbox = ob

	leaveDuringRequest(t, prov.held, "", func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", id)
		s.handleApproveInteraction(w, r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", vUsername)))
	})

	if store.approvedPayload == nil {
		t.Fatal("the approval was not committed")
	}
	rec := readRecord(t, capturedOutbox{eventType: "interaction.executed", payload: store.approvedPayload})
	if rec.Status != statusCancelled || rec.Response.Error == "" {
		t.Errorf("status = %q, error = %q, want a cancelled record", rec.Status, rec.Response.Error)
	}
	if rec.Response.Tokens.Input != 20 || rec.Response.Tokens.Output != 4 || len(rec.Response.Calls) != 2 {
		t.Errorf("tokens = %+v over %d calls, want the two finished calls", rec.Response.Tokens, len(rec.Response.Calls))
	}
	// The notifier routes the outcome to the caller by pending_id.
	if !strings.Contains(string(store.approvedPayload), `"pending_id":"`+id+`"`) {
		t.Errorf("record %s names no pending_id", store.approvedPayload)
	}
	checkFinishedCalls(t, ob.events)
}

// mentionStore is a discussion in a forum with two agents.
type mentionStore struct{ forums.Store }

func (mentionStore) LoadDiscussionForPost(context.Context, string, string) (forums.DiscussionPostContext, error) {
	return forums.DiscussionPostContext{ForumID: vUUID, Status: "open"}, nil
}

func (mentionStore) ListForumAgents(context.Context, string) ([]forums.ForumAgentMember, error) {
	return []forums.ForumAgentMember{
		{AgentID: vUUID, AgentName: "helper", TriggerMode: "mention"},
		{AgentID: "55555555-5555-5555-5555-555555555555", AgentName: "second", TriggerMode: "mention"},
	}, nil
}

type savedPosts struct{ discussion.DiscussionAdapter }

func (savedPosts) PostMessage(context.Context, discussion.PostMessageRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{MessageRef: "m1"}, nil
}

type noMirrors struct{ forums.BindingsGateway }

func (noMirrors) MirrorDiscussionViaBindings(context.Context, string, string, string, string, string, string) {
}

func TestForumMention_PosterLeavesPartWayThroughTheRun(t *testing.T) {
	prov, llm := heldToolLoop(t)
	access := allowedAccess("helper")
	access.Agent.SystemPrompt = "be helpful"
	ob := &liveOutbox{}
	s := &server{logger: discardLogger(), llm: llm}
	d := &forums.Deps{
		Store:       mentionStore{},
		Collectives: happyResolver(),
		Logger:      discardLogger(),
		Discussion:  savedPosts{},
		Bindings:    noMirrors{},
		Registry:    forumsRegistryAdapter{resolver: fakeAccessResolver{resp: access}},
		LLM:         forumsAgentInvoker{srv: s},
		Skills:      noSkills{},
		Outbox:      &outboxemit.Emitter{Outbox: ob, Logger: discardLogger()},
	}

	leaveDuringRequest(t, prov.held, `{"text":"@helper @second hi"}`, func(w http.ResponseWriter, r *http.Request) {
		r.SetPathValue("id", vUUID)
		d.HandlePostMessage(w, r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", vUsername)))
	})

	if len(ob.events) != 3 {
		t.Fatalf("events = %d, want one record and one usage row per finished call", len(ob.events))
	}
	rec := readRecord(t, ob.events[0])
	if rec.Status != statusCancelled || rec.Response.Error == "" {
		t.Errorf("status = %q, error = %q, want a cancelled record", rec.Status, rec.Response.Error)
	}
	if rec.Response.Tokens.Input != 20 || rec.Response.Tokens.Output != 4 || len(rec.Response.Calls) != 2 {
		t.Errorf("tokens = %+v over %d calls, want the two finished calls", rec.Response.Tokens, len(rec.Response.Calls))
	}
	checkFinishedCalls(t, ob.events[1:])
}

type noSkills struct{}

func (noSkills) ComposeSkillsContext(context.Context, string, string) string { return "" }
