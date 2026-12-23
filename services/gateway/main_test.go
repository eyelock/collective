package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestValidEngagementLevel(t *testing.T) {
	cases := []struct {
		in   string
		want bool
	}{
		{"probe", true},
		{"assistant", true},
		{"question", true},
		{"consultancy", true},
		{"PROBE", true},
		{"Assistant", true},
		{"", false},
		{"unknown", false},
		{"chat", false},
		{"assistance", false},
	}
	for _, c := range cases {
		if got := validEngagementLevel(c.in); got != c.want {
			t.Errorf("validEngagementLevel(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// nopLLM is a never-available LLM client — every invokeAgent call falls back
// to canned. Used to test the canned-path behaviour in isolation.
var nopLLM = &LLMClient{} // APIKey="" → Available()==false

func TestInvokeAgentCanned_KnownAgents(t *testing.T) {
	cases := []struct {
		name          string
		agent         string
		responseField string
		wantStatus    string
		wantContains  string
	}{
		{"joke", "tell-me-a-joke", "joke", "ok", `"joke"`},
		{"secret", "tell-me-a-secret", "secret", "ok", `"secret"`},
		{"music", "pick-me-some-music", "tune", "ok", `"tune"`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			body, status := invokeAgentCanned(c.agent, c.responseField)
			if status != c.wantStatus {
				t.Errorf("status = %q, want %q", status, c.wantStatus)
			}
			if !strings.Contains(string(body), c.wantContains) {
				t.Errorf("body %q missing %q", string(body), c.wantContains)
			}
			if !json.Valid(body) {
				t.Errorf("body is not valid JSON: %q", string(body))
			}
		})
	}
}

func TestInvokeAgentCanned_UnknownAgentReturnsError(t *testing.T) {
	body, status := invokeAgentCanned("no-such-agent", "answer")
	if status != "error" {
		t.Errorf("status = %q, want %q", status, "error")
	}
	if !json.Valid(body) {
		t.Errorf("body is not valid JSON: %q", string(body))
	}
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	if _, ok := parsed["error"]; !ok {
		t.Errorf("expected error field in body, got %v", parsed)
	}
}

func TestInvokeAgent_FallsBackWhenLLMUnavailable(t *testing.T) {
	// Even when an agent HAS a system_prompt, with no API key configured
	// we use the canned path. Pins the "fail safe" behaviour.
	agent := registryAgent{
		Name:          "tell-me-a-joke",
		SystemPrompt:  "Tell programming jokes.",
		ResponseField: "joke",
	}
	body, status, _ := invokeAgent(context.Background(), nopLLM, slog.New(slog.NewTextHandler(io.Discard, nil)), agent, json.RawMessage(`{}`), nil, "")
	if status != "ok" {
		t.Fatalf("status = %q", status)
	}
	if !strings.Contains(string(body), `"joke"`) {
		t.Errorf("expected joke field in fallback, got %s", string(body))
	}
	// Canned responses must NOT include model / tokens.
	if strings.Contains(string(body), `"tokens"`) {
		t.Errorf("canned fallback should not surface tokens, got %s", string(body))
	}
}

func TestInvokeAgent_FallsBackWhenLLMFails(t *testing.T) {
	// LLM is "available" (has a key) but the server returns an error.
	// We must still respond (canned) rather than 500.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"overloaded_error","message":"too busy"}}`))
	}))
	defer srv.Close()

	llm := &LLMClient{
		APIKey:   "test-key",
		Model:    "claude-haiku-4-5",
		Endpoint: srv.URL,
		HTTP:     http.DefaultClient,
	}
	agent := registryAgent{
		Name:          "tell-me-a-joke",
		SystemPrompt:  "Tell programming jokes.",
		ResponseField: "joke",
	}
	body, status, _ := invokeAgent(context.Background(), llm, slog.New(slog.NewTextHandler(io.Discard, nil)), agent, json.RawMessage(`{"query":"hello"}`), nil, "")
	if status != "ok" {
		t.Fatalf("status = %q (should fall back gracefully)", status)
	}
	if !strings.Contains(string(body), `"joke"`) {
		t.Errorf("fallback should produce joke field, got %s", string(body))
	}
}

func TestInvokeAgent_LLMSuccessSurfacesTextAndTokens(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Sanity: verify the gateway sent the system prompt + user message.
		buf, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(buf), "Tell programming jokes") {
			t.Errorf("system_prompt not forwarded, body: %s", string(buf))
		}
		if !strings.Contains(string(buf), "make me laugh") {
			t.Errorf("user message not forwarded, body: %s", string(buf))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"type": "message",
			"content": [{"type":"text","text":"Why did the developer go broke? Because they used up all their cache."}],
			"model": "claude-haiku-4-5",
			"usage": {"input_tokens": 12, "output_tokens": 18}
		}`))
	}))
	defer srv.Close()

	llm := &LLMClient{
		APIKey:   "test-key",
		Model:    "claude-haiku-4-5",
		Endpoint: srv.URL,
		HTTP:     http.DefaultClient,
	}
	agent := registryAgent{
		Name:          "tell-me-a-joke",
		SystemPrompt:  "Tell programming jokes.",
		ResponseField: "joke",
	}
	body, status, _ := invokeAgent(context.Background(), llm, slog.New(slog.NewTextHandler(io.Discard, nil)), agent, json.RawMessage(`{"query":"make me laugh"}`), nil, "")
	if status != "ok" {
		t.Fatalf("status = %q", status)
	}
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	if parsed["joke"] == "" || parsed["joke"] == nil {
		t.Errorf("joke field empty, got: %s", string(body))
	}
	if parsed["model"] != "claude-haiku-4-5" {
		t.Errorf("model not surfaced, got: %v", parsed["model"])
	}
	tokens, ok := parsed["tokens"].(map[string]any)
	if !ok {
		t.Fatalf("tokens block missing: %s", string(body))
	}
	if int(tokens["input_tokens"].(float64)) != 12 ||
		int(tokens["output_tokens"].(float64)) != 18 ||
		int(tokens["total_tokens"].(float64)) != 30 {
		t.Errorf("token breakdown wrong: %v", tokens)
	}
}

func TestExtractUserMessage(t *testing.T) {
	cases := []struct {
		name, in, want string
	}{
		{"query key", `{"query":"hello"}`, "hello"},
		{"question key", `{"question":"why?"}`, "why?"},
		{"text key", `{"text":"hi"}`, "hi"},
		{"prompt key", `{"prompt":"go"}`, "go"},
		{"first matching key wins", `{"query":"first","question":"second"}`, "first"},
		{"empty values are skipped", `{"query":"","question":"x"}`, "x"},
		{"empty payload", ``, ""},
		{"malformed JSON returns raw", `not json`, "not json"},
		{"no recognised keys returns serialised payload", `{"foo":"bar"}`, `{"foo":"bar"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := extractUserMessage(json.RawMessage(c.in))
			if got != c.want {
				t.Errorf("extractUserMessage(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}

func TestLLMClient_Available(t *testing.T) {
	if (&LLMClient{}).Available() {
		t.Error("client without key should not be Available")
	}
	if !(&LLMClient{APIKey: "x"}).Available() {
		t.Error("client with key should be Available")
	}
	var nilClient *LLMClient
	if nilClient.Available() {
		t.Error("nil client should not be Available")
	}
}

// ---- Capability probes (FR20) ---------------------------------------------

func unmarshalProbe(t *testing.T, body json.RawMessage) probeResponse {
	t.Helper()
	var r probeResponse
	if err := json.Unmarshal(body, &r); err != nil {
		t.Fatalf("unmarshal probe response: %v", err)
	}
	return r
}

func TestProbeAgent_JokeWithMatchingKeyword(t *testing.T) {
	body, status := probeAgent(registryAgent{Name: "tell-me-a-joke"}, json.RawMessage(`{"query":"tell me something funny"}`))
	if status != "ok" {
		t.Errorf("status = %q, want ok", status)
	}
	r := unmarshalProbe(t, body)
	if !r.CanHandle || r.Confidence < 0.8 {
		t.Errorf("expected high-confidence yes, got %+v", r)
	}
}

func TestProbeAgent_JokeWithoutMatchingKeyword(t *testing.T) {
	// A joke agent's "general willingness" still says yes, just lower confidence.
	body, status := probeAgent(registryAgent{Name: "tell-me-a-joke"}, json.RawMessage(`{"query":"quantum field theory"}`))
	if status != "ok" {
		t.Errorf("status = %q", status)
	}
	r := unmarshalProbe(t, body)
	if !r.CanHandle {
		t.Errorf("joke agent should fall back to yes, got %+v", r)
	}
	if r.Confidence >= 0.8 {
		t.Errorf("low-relevance probe should have low confidence, got %.2f", r.Confidence)
	}
}

func TestProbeAgent_SecretWithKeyword(t *testing.T) {
	body, _ := probeAgent(registryAgent{Name: "tell-me-a-secret"}, json.RawMessage(`{"query":"any hidden history?"}`))
	r := unmarshalProbe(t, body)
	if !r.CanHandle || r.Confidence < 0.8 {
		t.Errorf("expected high-confidence yes, got %+v", r)
	}
}

func TestProbeAgent_SecretWithoutKeyword(t *testing.T) {
	body, _ := probeAgent(registryAgent{Name: "tell-me-a-secret"}, json.RawMessage(`{"query":"cooking tips"}`))
	r := unmarshalProbe(t, body)
	if r.CanHandle {
		t.Errorf("secret agent should refuse off-topic probes, got %+v", r)
	}
}

func TestProbeAgent_UnknownAgent(t *testing.T) {
	// A name with no system prompt and no runtime can't run at all → hard no.
	body, status := probeAgent(registryAgent{Name: "no-such-agent"}, json.RawMessage(`{}`))
	if status != "error" {
		t.Errorf("status = %q, want error", status)
	}
	r := unmarshalProbe(t, body)
	if r.CanHandle {
		t.Error("unknown agent must not say it can handle anything")
	}
}

func TestProbeAgent_RealRegisteredAgentIsHandleable(t *testing.T) {
	// Regression: a real registered agent (system prompt or runtime) outside the
	// three demo names must probe as can_handle:true, not "unknown agent". The
	// old name-only stub vetoed every non-demo agent, so the Concierge declared
	// seeded agents (e.g. pick-me-some-music) off-limits and returned nothing.
	for _, agent := range []registryAgent{
		{Name: "pick-me-some-music", SystemPrompt: "You are The Selector."},
		{Name: "partner-hosted", RuntimeURL: "https://example.test/run"},
	} {
		body, status := probeAgent(agent, json.RawMessage(`{"query":"something to unwind to"}`))
		if status != "ok" {
			t.Errorf("%s: status = %q, want ok", agent.Name, status)
		}
		r := unmarshalProbe(t, body)
		if !r.CanHandle {
			t.Errorf("%s: real agent must be handleable, got %+v", agent.Name, r)
		}
	}
}

func TestProbeAgent_ReadsMultipleHintFields(t *testing.T) {
	// The probe accepts hints under any of: query, question, topic. Each
	// should be considered — this prevents future refactors from accidentally
	// dropping a field.
	for _, key := range []string{"query", "question", "topic"} {
		body, _ := probeAgent(registryAgent{Name: "tell-me-a-joke"}, json.RawMessage(fmt.Sprintf(`{%q:"a joke please"}`, key)))
		r := unmarshalProbe(t, body)
		if !r.CanHandle || r.Confidence < 0.8 {
			t.Errorf("hint via %q should match keyword, got %+v", key, r)
		}
	}
}

func TestContainsAny(t *testing.T) {
	cases := []struct {
		hay     string
		needles []string
		want    bool
	}{
		{"a quick joke", []string{"joke"}, true},
		{"a quick joke", []string{"funny", "joke"}, true},
		{"a quick joke", []string{"laugh"}, false},
		{"", []string{"joke"}, false},
		{"joke", nil, false},
	}
	for _, c := range cases {
		if got := containsAny(c.hay, c.needles...); got != c.want {
			t.Errorf("containsAny(%q, %v) = %v, want %v", c.hay, c.needles, got, c.want)
		}
	}
}
