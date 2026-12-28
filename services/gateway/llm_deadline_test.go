package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// A model that is slow to answer, such as one on the operator's own machine,
// must still reach whoever asked.

const slowAnswerText = "worth the wait"

// slowModel is a stand-in Anthropic endpoint that answers after delay. Each
// request the caller gives up on is reported on cancelled.
func slowModel(t *testing.T, delay time.Duration) (*LLMClient, <-chan struct{}, <-chan struct{}) {
	t.Helper()
	started := make(chan struct{}, 1)
	cancelled := make(chan struct{}, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body) // lets the server notice a hang-up
		started <- struct{}{}
		select {
		case <-r.Context().Done():
			cancelled <- struct{}{}
			return
		case <-release:
			return
		case <-time.After(delay):
		}
		reply, _ := json.Marshal(map[string]any{
			"type": "message", "model": "slow-model",
			"content": []map[string]string{{"type": "text", "text": slowAnswerText}},
			"usage":   map[string]int{"input_tokens": 1, "output_tokens": 1},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	// The client the gateway builds at start-up, pointed at the stand-in.
	llm := NewLLMClient("test-key", "slow-model")
	llm.providers[anthropicVendor] = newAnthropicProvider(srv.URL, llm.HTTP)
	return llm, started, cancelled
}

// servedInteract serves POST /v1/interactions with the server's own timeouts,
// for an agent answered by llm, and returns its URL.
func servedInteract(t *testing.T, llm *LLMClient, ob *fakeOutboxStore) string {
	t.Helper()
	access := allowedAccess("slow-poke")
	access.Agent.SystemPrompt = "Answer the question."
	s := interactServer(fakeAccessResolver{resp: access}, &fakeQuestionStore{}, ob)
	s.llm = llm
	authed := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.handleInteract(w, r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", vUsername)))
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := newHTTPServer(ln.Addr().String(), discardLogger(), authed)
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return "http://" + ln.Addr().String() + "/v1/interactions"
}

const slowAsk = `{"agent_id":"` + vUUID + `","payload":{"query":"take your time"}}`

func TestSlowAnswerReachesCaller(t *testing.T) {
	if testing.Short() {
		t.Skip("waits on a slow model")
	}
	t.Parallel()
	for name, delay := range map[string]time.Duration{
		"past the server write timeout": 11 * time.Second,
		"a 30 second answer":            31 * time.Second,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			llm, _, _ := slowModel(t, delay)
			ob := &fakeOutboxStore{}
			url := servedInteract(t, llm, ob)

			resp, err := http.Post(url, "application/json", strings.NewReader(slowAsk))
			if err != nil {
				t.Fatalf("the caller got no answer: %v", err)
			}
			defer func() { _ = resp.Body.Close() }()
			var got apitypes.InteractResponse
			if err := json.NewDecoder(resp.Body).Decode(&got); err != nil {
				t.Fatalf("decode: %v", err)
			}
			if got.Status != "ok" || !strings.Contains(string(got.Result), slowAnswerText) {
				t.Fatalf("status = %q, result = %s", got.Status, got.Result)
			}
		})
	}
}

func TestModelCallStopsWhenCallerLeaves(t *testing.T) {
	t.Parallel()
	llm, started, cancelled := slowModel(t, time.Minute)
	url := servedInteract(t, llm, &fakeOutboxStore{})

	ctx, leave := context.WithCancel(context.Background())
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(slowAsk))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		if resp, err := http.DefaultClient.Do(req); err == nil {
			_ = resp.Body.Close()
		}
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("the model was never called")
	}
	leave()
	<-done
	select {
	case <-cancelled:
	case <-time.After(5 * time.Second):
		t.Fatal("the model call went on after the caller left")
	}
}

// deadlineRecorder is a ResponseWriter that keeps the write deadline it is given.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	deadline time.Time
}

func (d *deadlineRecorder) SetWriteDeadline(t time.Time) error {
	d.deadline = t
	return nil
}

// runtimeDeadline records the deadline a Partner-runtime call is made under.
type runtimeDeadline struct {
	deadline time.Time
}

func (r *runtimeDeadline) Invoke(ctx context.Context, _ string, _ invokeRequest, _ time.Duration) (invokeResponse, string, error) {
	r.deadline, _ = ctx.Deadline()
	return invokeResponse{}, "ok", nil
}

// Every route that runs an agent does it through runAgent or invokeAgent, so
// the run itself is what bounds the call and moves the write deadline.
func TestAgentRunIsBoundedAndCanStillReply(t *testing.T) {
	llm, _, _ := slowModel(t, 0)
	for name, agent := range map[string]registryAgent{
		"local":           {Name: "slow-poke", SystemPrompt: "Answer the question."},
		"partner runtime": {Name: "slow-poke", RuntimeURL: "https://runtime.example"},
	} {
		t.Run(name, func(t *testing.T) {
			runtime := &runtimeDeadline{}
			var modelDeadline time.Time
			s := interactServer(fakeAccessResolver{}, &fakeQuestionStore{}, &fakeOutboxStore{})
			s.llm = llm
			s.runtime = runtime
			llm.providers[anthropicVendor] = deadlineProvider{llm.providers[anthropicVendor], &modelDeadline}
			run := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				s.runAgent(r.Context(), agentRun{Agent: agent, Req: apitypes.InteractRequest{Payload: json.RawMessage(`{"query":"hi"}`)}})
			})

			rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			before := time.Now()
			newHTTPServer("", discardLogger(), run).Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/", nil))

			called := modelDeadline
			if agent.RuntimeURL != "" {
				called = runtime.deadline
			}
			if called.IsZero() || called.After(time.Now().Add(modelRunTimeout)) {
				t.Errorf("run deadline = %v, want within %v", called, modelRunTimeout)
			}
			if rec.deadline.Before(before.Add(modelRunTimeout + replyGrace)) {
				t.Errorf("write deadline = %v, want %v past the start of the run", rec.deadline, modelRunTimeout+replyGrace)
			}
		})
	}
}

// deadlineProvider records the deadline a model call is made under.
type deadlineProvider struct {
	LLMProvider
	deadline *time.Time
}

func (p deadlineProvider) Complete(ctx context.Context, req LLMRequest) (*LLMResponse, error) {
	*p.deadline, _ = ctx.Deadline()
	return p.LLMProvider.Complete(ctx, req)
}
