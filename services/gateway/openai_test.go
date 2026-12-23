package main

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// openAITestServer returns an httptest server asserting the wire shape and
// echoing a canned completion with the given usage numbers.
func openAITestServer(t *testing.T, prompt, completion, cached int) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf, _ := io.ReadAll(r.Body)
		body := string(buf)
		// The GPT-5 line rejects max_tokens; the adapter must send
		// max_completion_tokens instead.
		if strings.Contains(body, `"max_tokens"`) {
			t.Errorf("adapter sent legacy max_tokens: %s", body)
		}
		if !strings.Contains(body, `"max_completion_tokens"`) {
			t.Errorf("adapter omitted max_completion_tokens: %s", body)
		}
		if r.Header.Get("Authorization") != "Bearer sk-test" {
			t.Errorf("missing/garbled bearer auth: %q", r.Header.Get("Authorization"))
		}
		w.Header().Set("Content-Type", "application/json")
		resp := map[string]any{
			"choices": []any{map[string]any{"message": map[string]any{"content": "ok"}}},
			"model":   "gpt-5.5",
			"usage": map[string]any{
				"prompt_tokens":         prompt,
				"completion_tokens":     completion,
				"prompt_tokens_details": map[string]any{"cached_tokens": cached},
			},
		}
		_ = json.NewEncoder(w).Encode(resp)
	}))
}

func TestOpenAIProvider_SuccessAndBucketMapping(t *testing.T) {
	// prompt 100 of which 40 cached → input bucket must be 60 (uncached only),
	// cache_read 40, so cached tokens never price at input+read.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(buf), "Be helpful") {
			t.Errorf("system prompt not forwarded: %s", string(buf))
		}
		if !strings.Contains(string(buf), "hello there") {
			t.Errorf("user message not forwarded: %s", string(buf))
		}
		if strings.Contains(string(buf), `"max_tokens"`) {
			t.Errorf("adapter sent legacy max_tokens: %s", string(buf))
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"choices": [{"message": {"content": "hi back"}}],
			"model": "gpt-5.5",
			"usage": {"prompt_tokens": 100, "completion_tokens": 25, "prompt_tokens_details": {"cached_tokens": 40}}
		}`))
	}))
	defer srv.Close()

	p := newOpenAIProvider(srv.URL, http.DefaultClient)
	resp, err := p.Complete(context.Background(), LLMRequest{
		Model:        "gpt-5.5",
		APIKey:       "sk-test",
		SystemPrompt: "Be helpful.",
		UserMessage:  "hello there",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Vendor != openAIVendor {
		t.Errorf("vendor = %q, want openai", resp.Vendor)
	}
	if resp.Text != "hi back" {
		t.Errorf("text = %q", resp.Text)
	}
	if resp.Tokens.Input != 60 {
		t.Errorf("input bucket = %d, want 60 (uncached = prompt - cached)", resp.Tokens.Input)
	}
	if resp.Tokens.CacheRead != 40 {
		t.Errorf("cache_read = %d, want 40", resp.Tokens.CacheRead)
	}
	if resp.Tokens.Output != 25 {
		t.Errorf("output = %d, want 25", resp.Tokens.Output)
	}
	if resp.Tokens.Total != 125 {
		t.Errorf("total = %d, want 125 (prompt + completion)", resp.Tokens.Total)
	}
}

func TestOpenAIProvider_NoCacheDetails(t *testing.T) {
	// Absent prompt_tokens_details → all prompt tokens are uncached input.
	srv := openAITestServer(t, 80, 10, 0)
	defer srv.Close()
	p := newOpenAIProvider(srv.URL, http.DefaultClient)
	resp, err := p.Complete(context.Background(), LLMRequest{Model: "gpt-5.4", APIKey: "sk-test", UserMessage: "x"})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if resp.Tokens.Input != 80 || resp.Tokens.CacheRead != 0 {
		t.Errorf("buckets = input %d / read %d, want 80 / 0", resp.Tokens.Input, resp.Tokens.CacheRead)
	}
}

func TestOpenAIProvider_ErrorsPropagate(t *testing.T) {
	cases := []struct {
		name    string
		req     LLMRequest
		handler http.HandlerFunc
		wantSub string
	}{
		{
			name:    "missing api key",
			req:     LLMRequest{Model: "gpt-5.5"},
			wantSub: "no API key",
		},
		{
			name:    "missing model",
			req:     LLMRequest{APIKey: "sk-test"},
			wantSub: "no model",
		},
		{
			name: "vendor rejects key",
			req:  LLMRequest{Model: "gpt-5.5", APIKey: "sk-test"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided"}}`))
			},
			wantSub: "Incorrect API key",
		},
		{
			name: "empty content",
			req:  LLMRequest{Model: "gpt-5.5", APIKey: "sk-test"},
			handler: func(w http.ResponseWriter, r *http.Request) {
				_, _ = w.Write([]byte(`{"choices":[{"message":{"content":""}}],"model":"gpt-5.5","usage":{}}`))
			},
			wantSub: "empty content",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			endpoint := openAIEndpoint
			if c.handler != nil {
				srv := httptest.NewServer(c.handler)
				defer srv.Close()
				endpoint = srv.URL
			}
			p := newOpenAIProvider(endpoint, http.DefaultClient)
			_, err := p.Complete(context.Background(), c.req)
			if err == nil {
				t.Fatalf("expected error containing %q, got nil", c.wantSub)
			}
			if !strings.Contains(err.Error(), c.wantSub) {
				t.Errorf("error = %v, want substring %q", err, c.wantSub)
			}
		})
	}
}

// The dispatcher routes a resolved openai vendor to the registered adapter, and
// invokeAgent fails honest (never canned) when a configured BYOK key is rejected.
func TestInvokeAgent_OpenAIResolvedFailsHonest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided"}}`))
	}))
	defer srv.Close()

	llm := &LLMClient{
		providers: map[string]LLMProvider{
			openAIVendor: newOpenAIProvider(srv.URL, http.DefaultClient),
		},
	}
	agent := registryAgent{Name: "tell-me-a-joke", SystemPrompt: "Tell jokes.", ResponseField: "joke"}
	resolved := &resolvedLLM{Vendor: openAIVendor, Model: "gpt-5.5", APIKey: "sk-bad", KeySource: keySourcePartner}

	body, status, llmResp := invokeAgent(context.Background(), llm, slog.New(slog.NewTextHandler(io.Discard, nil)), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "error" {
		t.Fatalf("status = %q, want error (fail honest, not canned)", status)
	}
	if llmResp != nil {
		t.Errorf("llmResp should be nil on honest failure")
	}
	if strings.Contains(string(body), "broke") || strings.Contains(string(body), "joke") && !strings.Contains(string(body), "error") {
		t.Errorf("must not return the canned joke on a configured-key failure: %s", string(body))
	}
	if !strings.Contains(string(body), "openai") {
		t.Errorf("honest error should name the vendor: %s", string(body))
	}
}

func TestOpenAIProvider_Validate(t *testing.T) {
	cases := []struct {
		name    string
		key     string
		handler http.HandlerFunc
		wantErr string // "" → expect success
	}{
		{
			name: "accepted",
			key:  "sk-good",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					t.Errorf("probe should be GET, got %s", r.Method)
				}
				if r.Header.Get("Authorization") != "Bearer sk-good" {
					t.Errorf("probe missing bearer: %q", r.Header.Get("Authorization"))
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"gpt-5.5"}]}`))
			},
		},
		{
			name: "rejected",
			key:  "sk-bad",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":{"message":"Incorrect API key provided"}}`))
			},
			wantErr: "Incorrect API key",
		},
		{
			name:    "empty key never hits the network",
			key:     "",
			wantErr: "no API key",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			endpoint := openAIEndpoint
			if c.handler != nil {
				srv := httptest.NewServer(c.handler)
				defer srv.Close()
				endpoint = srv.URL + "/chat/completions" // Validate derives /models from this
			}
			p := newOpenAIProvider(endpoint, http.DefaultClient)
			err := p.Validate(context.Background(), c.key)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Fatalf("err = %v, want substring %q", err, c.wantErr)
			}
		})
	}
}

// A resolved openai vendor with a working key dispatches through the adapter and
// surfaces the reply (the happy partner-BYOK path on the gateway invoke route).
func TestInvokeAgent_OpenAIResolvedSuccess(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"a gpt reply"}}],"model":"gpt-5.5","usage":{"prompt_tokens":10,"completion_tokens":5}}`))
	}))
	defer srv.Close()

	llm := &LLMClient{
		providers: map[string]LLMProvider{
			openAIVendor: newOpenAIProvider(srv.URL, http.DefaultClient),
		},
	}
	agent := registryAgent{Name: "tell-me-a-joke", SystemPrompt: "Tell jokes.", ResponseField: "joke"}
	resolved := &resolvedLLM{Vendor: openAIVendor, Model: "gpt-5.5", APIKey: "sk-good", KeySource: keySourcePartner}

	body, status, llmResp := invokeAgent(context.Background(), llm, slog.New(slog.NewTextHandler(io.Discard, nil)), agent, json.RawMessage(`{"query":"hi"}`), resolved, "")
	if status != "ok" {
		t.Fatalf("status = %q, want ok", status)
	}
	if llmResp == nil || llmResp.KeySource != keySourcePartner {
		t.Fatalf("llmResp should carry partner key_source, got %+v", llmResp)
	}
	var parsed map[string]any
	_ = json.Unmarshal(body, &parsed)
	if parsed["joke"] != "a gpt reply" {
		t.Errorf("reply not surfaced: %s", string(body))
	}
}

// TestOpenAIProvider_SkillsContextForwarded verifies the skills block is sent as
// a separate system message ahead of the persona (ADR-0138 + ADR-0062).
func TestOpenAIProvider_SkillsContextForwarded(t *testing.T) {
	var gotMessages []openAIMessage
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []openAIMessage `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		gotMessages = req.Messages
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}],"model":"gpt-5.5","usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":0}}}`))
	}))
	defer srv.Close()

	p := newOpenAIProvider(srv.URL, http.DefaultClient)
	_, err := p.Complete(context.Background(), LLMRequest{
		Model:         "gpt-5.5",
		APIKey:        "sk-test",
		SkillsContext: "SKILLS_BLOCK",
		SystemPrompt:  "Be helpful.",
		UserMessage:   "hi",
	})
	if err != nil {
		t.Fatalf("Complete: %v", err)
	}
	var systemMsgs []string
	for _, m := range gotMessages {
		if m.Role == "system" {
			systemMsgs = append(systemMsgs, m.Content)
		}
	}
	if len(systemMsgs) < 2 {
		t.Fatalf("expected 2 system messages (skills + persona), got %d: %v", len(systemMsgs), systemMsgs)
	}
	if systemMsgs[0] != "SKILLS_BLOCK" {
		t.Errorf("first system message must be skills block, got %q", systemMsgs[0])
	}
	if systemMsgs[1] != "Be helpful." {
		t.Errorf("second system message must be persona, got %q", systemMsgs[1])
	}
}
