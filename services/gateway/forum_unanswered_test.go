package main

// A forum agent run that leaves no reply is still recorded and metered
// (collective #291).

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
)

// mentionHelper posts "@helper hi" in a forum and returns the events written.
// mentionStore cannot save an agent's message, so a reply fails the test.
func mentionHelper(ctx context.Context, s *server, change func(*registryAgent)) []capturedOutbox {
	access := allowedAccess("helper")
	access.Agent.SystemPrompt = "be helpful"
	if change != nil {
		change(&access.Agent)
	}
	ob := &liveOutbox{}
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
	r := ctxReq(http.MethodPost, "/v1/discussions/"+vUUID+"/messages", `{"text":"@helper hi"}`,
		vCaller, vSlug, map[string]string{"id": vUUID})
	// The request's values with the test's time limit, if it has one.
	if deadline, ok := ctx.Deadline(); ok {
		limited, cancel := context.WithDeadline(r.Context(), deadline)
		defer cancel()
		r = r.WithContext(limited)
	}
	d.HandlePostMessage(httptest.NewRecorder(), r)
	return ob.events
}

// checkRecord checks the discussion record that leads events.
func checkRecord(t *testing.T, events []capturedOutbox, status string) {
	t.Helper()
	if len(events) == 0 {
		t.Fatal("nothing was recorded")
	}
	if rec := readRecord(t, events[0]); rec.Status != status {
		t.Errorf("status = %q, want %q", rec.Status, status)
	}
	if got := payloadField(t, events[0], "engagement_level"); got != "discussion" {
		t.Errorf("engagement_level = %q, want discussion", got)
	}
}

func payloadField(t *testing.T, e capturedOutbox, key string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(e.payload, &m); err != nil {
		t.Fatal(err)
	}
	v, _ := m[key].(string)
	return v
}

func TestForumMention_FailedRunIsRecordedAndMetered(t *testing.T) {
	// Two tool calls, then the third call fails.
	prov := &failingProvider{scriptedProvider: scriptedProvider{vendor: "anthropic", script: []*LLMResponse{toolUse("t1"), toolUse("t2")}}, failAt: 3}
	runs := 0
	llm, _ := loopAgentSetup(t, prov, echoTools(&runs, 5))
	llm.APIKey = "k"

	events := mentionHelper(context.Background(), &server{logger: discardLogger(), llm: llm}, nil)

	checkRecord(t, events, "error")
	checkFinishedCalls(t, events[1:])
}

func TestForumMention_RunOutOfTimeIsRecordedAndMetered(t *testing.T) {
	// The third call is held until the time runs out.
	_, llm := heldToolLoop(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	events := mentionHelper(ctx, &server{logger: discardLogger(), llm: llm}, nil)

	checkRecord(t, events, "error")
	checkFinishedCalls(t, events[1:])
}

func TestForumMention_RuntimeTimeoutIsRecorded(t *testing.T) {
	rt := &fakeRuntime{status: "timeout", err: context.DeadlineExceeded}

	events := mentionHelper(context.Background(), &server{logger: discardLogger(), llm: nopLLM, runtime: rt}, onRuntime)

	checkRecord(t, events, "timeout")
	if len(events) != 1 {
		t.Errorf("events = %d, want the record alone: a runtime reports no usage without an answer", len(events))
	}
}

func TestForumMention_EmptyAnswerIsRecordedAndMetered(t *testing.T) {
	prov := &scriptedProvider{vendor: "anthropic", script: []*LLMResponse{
		{Tokens: LLMTokenUsage{Input: 10, Output: 2, Total: 12}},
	}}
	llm, _ := loopAgentSetup(t, prov, nil)
	llm.APIKey = "k"

	events := mentionHelper(context.Background(), &server{logger: discardLogger(), llm: llm}, nil)

	checkRecord(t, events, "ok")
	if len(events) != 2 || events[1].eventType != "llm.usage" {
		t.Fatalf("events = %d, want the record and one usage row", len(events))
	}
	if got := readUsage(t, events[1]); got != (usageTokens{10, 2}) {
		t.Errorf("usage = %+v, want 10 in and 2 out", got)
	}
}

func TestForumMention_RunNotMadeIsNotRecorded(t *testing.T) {
	for name, store := range map[string]*fakePendingStore{
		"waits for the owner": {},
		"could not be queued": {parkErr: errors.New("db down")},
	} {
		t.Run(name, func(t *testing.T) {
			s := &server{logger: discardLogger(), llm: nopLLM, pending: store}
			if events := mentionHelper(context.Background(), s, approvalGated); len(events) != 0 {
				t.Errorf("events = %d, want none from the forum", len(events))
			}
		})
	}
}

// A runtime words its own status, so one that reads like a run that was not
// made is still the status of a run.
func TestForumMention_RuntimeStatusIsNotTakenForNoRun(t *testing.T) {
	for _, status := range []string{"pending_approval", forums.StatusNotQueued, forums.StatusNotTakingRequests} {
		t.Run(status, func(t *testing.T) {
			rt := &fakeRuntime{status: status}

			events := mentionHelper(context.Background(), &server{logger: discardLogger(), llm: nopLLM, runtime: rt}, onRuntime)

			checkRecord(t, events, status)
		})
	}
}

type usageTokens struct{ Input, Output int }

func readUsage(t *testing.T, e capturedOutbox) usageTokens {
	t.Helper()
	var p struct {
		Input  int `json:"input_tokens"`
		Output int `json:"output_tokens"`
	}
	if err := json.Unmarshal(e.payload, &p); err != nil {
		t.Fatal(err)
	}
	return usageTokens{p.Input, p.Output}
}
