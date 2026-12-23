package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
)

// scriptedProvider answers each call from a script and records every request.
type scriptedProvider struct {
	vendor string
	script []*LLMResponse
	reqs   []LLMRequest
}

func (s *scriptedProvider) Vendor() string                         { return s.vendor }
func (s *scriptedProvider) Validate(context.Context, string) error { return nil }
func (s *scriptedProvider) Embed(context.Context, EmbedRequest) (*EmbedResponse, error) {
	return nil, errEmbeddingsUnsupported
}
func (s *scriptedProvider) Complete(_ context.Context, r LLMRequest) (*LLMResponse, error) {
	i := len(s.reqs)
	s.reqs = append(s.reqs, r)
	if i >= len(s.script) {
		i = len(s.script) - 1
	}
	c := *s.script[i]
	c.Vendor, c.Model = s.vendor, r.Model
	return &c, nil
}

func toolUse(id string) *LLMResponse {
	return &LLMResponse{ToolCalls: []LLMToolCall{{ID: id, Name: "echo", Input: json.RawMessage(`{"x":1}`)}}, Tokens: LLMTokenUsage{Input: 10, Output: 2, Total: 12}}
}

func echoTools(n *int, max int) *toolSet {
	return &toolSet{
		Defs:          []LLMTool{{Name: "echo", Description: "echo"}},
		MaxIterations: max,
		Run: func(_ context.Context, c LLMToolCall) (string, error) {
			*n++
			return "echoed " + string(c.Input), nil
		},
	}
}

func loopAgentSetup(t *testing.T, p LLMProvider, ts *toolSet) (*LLMClient, *resolvedLLM) {
	t.Helper()
	old := agentToolSource
	agentToolSource = func(registryAgent) *toolSet { return ts }
	t.Cleanup(func() { agentToolSource = old })
	return clientWithProvider(p), &resolvedLLM{Vendor: p.Vendor(), Model: "m", APIKey: "k", KeySource: keySourcePartner}
}

func TestToolLoop_CallsToolMoreThanOnceThenAnswers(t *testing.T) {
	prov := &scriptedProvider{vendor: "anthropic", script: []*LLMResponse{
		toolUse("t1"), toolUse("t2"),
		{Text: "done", Tokens: LLMTokenUsage{Input: 20, Output: 5, Total: 25}},
	}}
	n := 0
	llm, resolved := loopAgentSetup(t, prov, echoTools(&n, 5))
	agent := registryAgent{Name: "x", SystemPrompt: "p", ResponseField: "answer"}

	body, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "ok" || resp.Text != "done" {
		t.Fatalf("status=%q text=%q", status, resp.Text)
	}
	if n != 2 || len(prov.reqs) != 3 {
		t.Fatalf("tool ran %d times, model called %d times; want 2 and 3", n, len(prov.reqs))
	}
	if got := len(prov.reqs[2].History); got != 2 {
		t.Errorf("third call history turns = %d, want 2", got)
	}
	if len(resp.Calls) != 3 || resp.Tokens.Input != 40 || resp.Tokens.Output != 9 {
		t.Errorf("calls=%d tokens=%+v, want 3 calls summing to in=40 out=9", len(resp.Calls), resp.Tokens)
	}
	for i, c := range resp.Calls {
		if c.KeySource != keySourcePartner {
			t.Errorf("call %d key_source = %q, want stamped", i, c.KeySource)
		}
	}
	var rec struct {
		Calls []struct {
			Tools []string `json:"tools"`
		} `json:"calls"`
	}
	_ = json.Unmarshal(body, &rec)
	if len(rec.Calls) != 3 || rec.Calls[0].Tools[0] != "echo" {
		t.Errorf("interaction record calls = %+v, want 3 calls, first using echo", rec.Calls)
	}
}

func TestToolLoop_StopsAtCap(t *testing.T) {
	prov := &scriptedProvider{vendor: "anthropic", script: []*LLMResponse{toolUse("t")}} // never answers
	n := 0
	llm, resolved := loopAgentSetup(t, prov, echoTools(&n, 3))
	agent := registryAgent{Name: "x", SystemPrompt: "p"}

	_, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "ok" {
		t.Fatalf("status = %q", status)
	}
	if len(prov.reqs) != 3 || len(resp.Calls) != 3 {
		t.Fatalf("model calls = %d, want exactly the cap of 3", len(prov.reqs))
	}
	if n != 2 {
		t.Errorf("tool ran %d times, want 2 (the capped final call is not executed)", n)
	}
	// The capped call keeps the tool definitions (the history holds tool_use
	// blocks, which the API rejects without them) but forbids a tool call.
	if len(prov.reqs[2].Tools) != 1 || !prov.reqs[2].NoToolUse || prov.reqs[0].NoToolUse || prov.reqs[1].NoToolUse {
		t.Errorf("capped call: tools=%d NoToolUse=%v (earlier: %v, %v), want tools kept and NoToolUse only on the last",
			len(prov.reqs[2].Tools), prov.reqs[2].NoToolUse, prov.reqs[0].NoToolUse, prov.reqs[1].NoToolUse)
	}
	if resp.Text != toolCapNotice {
		t.Errorf("text = %q, want the cap notice", resp.Text)
	}
}

func TestToolLoop_ToolErrorReachesModel(t *testing.T) {
	prov := &scriptedProvider{vendor: "anthropic", script: []*LLMResponse{toolUse("t"), {Text: "sorry"}}}
	ts := &toolSet{Defs: []LLMTool{{Name: "echo"}}, Run: func(context.Context, LLMToolCall) (string, error) { return "", errors.New("boom") }}
	llm, resolved := loopAgentSetup(t, prov, ts)
	_, _, resp := invokeAgent(context.Background(), llm, quietLogger(), registryAgent{Name: "x", SystemPrompt: "p"}, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if resp.Text != "sorry" {
		t.Fatalf("text = %q", resp.Text)
	}
	r := prov.reqs[1].History[0].Results[0]
	if !r.IsError || !strings.Contains(r.Content, "boom") {
		t.Errorf("result = %+v, want an is_error result carrying the error", r)
	}
}

func TestNoTools_StaysSingleShot(t *testing.T) {
	prov := &scriptedProvider{vendor: "anthropic", script: []*LLMResponse{{Text: "hi", Tokens: LLMTokenUsage{Input: 1}}}}
	llm, resolved := loopAgentSetup(t, prov, nil)
	body, _, resp := invokeAgent(context.Background(), llm, quietLogger(), registryAgent{Name: "x", SystemPrompt: "p"}, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if len(prov.reqs) != 1 || resp.Calls != nil || strings.Contains(string(body), `"calls"`) {
		t.Errorf("single-shot path changed: reqs=%d calls=%v body=%s", len(prov.reqs), resp.Calls, body)
	}
}

func TestAnthropicAdapter_ToolUseWire(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"type":"message","model":"m","content":[{"type":"text","text":"let me look"},{"type":"tool_use","id":"tu1","name":"echo","input":{"x":1}}],"usage":{"input_tokens":3,"output_tokens":4}}`))
	}))
	defer srv.Close()
	p := newAnthropicProvider(srv.URL, srv.Client())
	resp, err := p.Complete(context.Background(), LLMRequest{
		Model: "m", APIKey: "k", UserMessage: "hi",
		Tools: []LLMTool{{Name: "echo", Description: "d"}},
		History: []LLMTurn{{Calls: []LLMToolCall{{ID: "tu0", Name: "echo", Input: json.RawMessage(`{}`)}},
			Results: []LLMToolResult{{CallID: "tu0", Content: "r"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].ID != "tu1" || resp.Text != "let me look" {
		t.Errorf("resp = %+v", resp)
	}
	if tools, _ := got["tools"].([]any); len(tools) != 1 {
		t.Errorf("tools not sent: %v", got["tools"])
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("messages = %d, want user + assistant tool_use + user tool_result", len(msgs))
	}
	last, _ := json.Marshal(msgs[2])
	if !strings.Contains(string(last), `"tool_result"`) || !strings.Contains(string(last), `"tool_use_id":"tu0"`) {
		t.Errorf("last message = %s", last)
	}
}

func TestOpenAIAdapter_ToolCallWire(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"model":"g","choices":[{"message":{"content":"","tool_calls":[{"id":"c1","type":"function","function":{"name":"echo","arguments":"{\"x\":1}"}}]}}],"usage":{"prompt_tokens":5,"completion_tokens":6}}`))
	}))
	defer srv.Close()
	p := newOpenAIProvider(srv.URL, srv.Client())
	resp, err := p.Complete(context.Background(), LLMRequest{
		Model: "g", APIKey: "k", UserMessage: "hi",
		Tools: []LLMTool{{Name: "echo"}},
		History: []LLMTurn{{Calls: []LLMToolCall{{ID: "c0", Name: "echo", Input: json.RawMessage(`{}`)}},
			Results: []LLMToolResult{{CallID: "c0", Content: "r"}}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "echo" || string(resp.ToolCalls[0].Input) != `{"x":1}` {
		t.Errorf("resp = %+v", resp)
	}
	msgs, _ := got["messages"].([]any)
	if len(msgs) != 3 { // user, assistant(tool_calls), tool
		t.Fatalf("messages = %d, want 3", len(msgs))
	}
	tm, _ := json.Marshal(msgs[2])
	if !strings.Contains(string(tm), `"role":"tool"`) || !strings.Contains(string(tm), `"tool_call_id":"c0"`) {
		t.Errorf("tool message = %s", tm)
	}
}

// A model that returns no text on the capped call (tool_choice none) gets the
// honest cap notice, not an error.
func TestToolLoop_EmptyTextAtCapGetsNotice(t *testing.T) {
	prov := &scriptedProvider{vendor: "anthropic", script: []*LLMResponse{toolUse("t1"), {Tokens: LLMTokenUsage{Input: 5}}}}
	n := 0
	llm, resolved := loopAgentSetup(t, prov, echoTools(&n, 2))
	_, status, resp := invokeAgent(context.Background(), llm, quietLogger(), registryAgent{Name: "x", SystemPrompt: "p"}, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "ok" || resp == nil || resp.Text != toolCapNotice {
		t.Fatalf("status=%q resp=%+v, want ok with the cap notice", status, resp)
	}
}

// failingProvider answers from script, then errors on call number failAt (1-based).
type failingProvider struct {
	scriptedProvider
	failAt int
}

func (f *failingProvider) Complete(ctx context.Context, r LLMRequest) (*LLMResponse, error) {
	if len(f.reqs)+1 == f.failAt {
		f.reqs = append(f.reqs, r)
		return nil, errors.New("upstream 503")
	}
	return f.scriptedProvider.Complete(ctx, r)
}

// When call 3 fails, the two calls already paid for still get llm.usage rows.
func TestToolLoop_ErrorMidLoopStillWritesLedgerRows(t *testing.T) {
	prov := &failingProvider{scriptedProvider: scriptedProvider{vendor: "anthropic", script: []*LLMResponse{toolUse("t1"), toolUse("t2")}}, failAt: 3}
	n := 0
	llm, resolved := loopAgentSetup(t, prov, echoTools(&n, 5))
	agent := registryAgent{Name: "x", SystemPrompt: "p"}

	body, status, resp := invokeAgent(context.Background(), llm, quietLogger(), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "error" {
		t.Fatalf("status = %q body=%s, want honest error for a partner key", status, body)
	}
	if resp == nil || len(resp.Calls) != 2 {
		t.Fatalf("partial response = %+v, want the 2 calls already made", resp)
	}
	ob := &fakeOutboxStore{}
	s := &server{outbox: ob, logger: quietLogger()}
	if _, err := s.emitOutbox(context.Background(), "c1", "interaction.executed", agent, "p1", apitypes.InteractRequest{EngagementLevel: "assistant"}, body, status, nil, resp); err != nil {
		t.Fatal(err)
	}
	usage := 0
	for _, e := range ob.events {
		if e.eventType == "llm.usage" {
			usage++
		}
	}
	if usage != 2 {
		t.Errorf("llm.usage rows = %d, want 2 (events: %+v)", usage, ob.events)
	}
}

// A single-shot failure spent nothing, so it hands back no usage.
func TestPartialUsage_NoneForSingleShotFailure(t *testing.T) {
	if partialUsage(nil) != nil || partialUsage(&LLMResponse{}) != nil {
		t.Error("partialUsage should be nil without loop calls")
	}
}

func TestAnthropicAdapter_CappedCallKeepsToolsAndSendsToolChoiceNone(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"type":"message","model":"m","content":[],"usage":{"input_tokens":3,"output_tokens":0}}`))
	}))
	defer srv.Close()
	p := newAnthropicProvider(srv.URL, srv.Client())
	resp, err := p.Complete(context.Background(), LLMRequest{
		Model: "m", APIKey: "k", UserMessage: "hi", NoToolUse: true,
		Tools: []LLMTool{{Name: "echo"}},
		History: []LLMTurn{{Calls: []LLMToolCall{{ID: "tu0", Name: "echo", Input: json.RawMessage(`{}`)}},
			Results: []LLMToolResult{{CallID: "tu0", Content: "r"}}}},
	})
	if err != nil {
		t.Fatalf("empty content on a capped call must not error: %v", err)
	}
	if resp.Text != "" {
		t.Errorf("text = %q", resp.Text)
	}
	if tools, _ := got["tools"].([]any); len(tools) != 1 {
		t.Errorf("tools = %v, want kept", got["tools"])
	}
	if tc, _ := got["tool_choice"].(map[string]any); tc["type"] != "none" {
		t.Errorf("tool_choice = %v, want {type: none}", got["tool_choice"])
	}
}

func TestOpenAIAdapter_CappedCallKeepsToolsAndSendsToolChoiceNone(t *testing.T) {
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = w.Write([]byte(`{"model":"g","choices":[{"message":{"content":""}}],"usage":{"prompt_tokens":5,"completion_tokens":0}}`))
	}))
	defer srv.Close()
	p := newOpenAIProvider(srv.URL, srv.Client())
	if _, err := p.Complete(context.Background(), LLMRequest{
		Model: "g", APIKey: "k", UserMessage: "hi", NoToolUse: true,
		Tools: []LLMTool{{Name: "echo"}},
	}); err != nil {
		t.Fatalf("empty content on a capped call must not error: %v", err)
	}
	if tools, _ := got["tools"].([]any); len(tools) != 1 {
		t.Errorf("tools = %v, want kept", got["tools"])
	}
	if got["tool_choice"] != "none" {
		t.Errorf("tool_choice = %v, want none", got["tool_choice"])
	}
}
