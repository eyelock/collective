package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicProvider_Validate(t *testing.T) {
	cases := []struct {
		name    string
		key     string
		handler http.HandlerFunc
		wantErr string
	}{
		{
			name: "accepted",
			key:  "sk-ant-good",
			handler: func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("x-api-key") != "sk-ant-good" {
					t.Errorf("probe missing x-api-key: %q", r.Header.Get("x-api-key"))
				}
				if r.Header.Get("anthropic-version") == "" {
					t.Errorf("probe missing anthropic-version header")
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"claude-haiku-4-5"}]}`))
			},
		},
		{
			name: "rejected",
			key:  "sk-ant-bad",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(401)
				_, _ = w.Write([]byte(`{"error":{"message":"invalid x-api-key"}}`))
			},
			wantErr: "invalid x-api-key",
		},
		{name: "empty key", key: "", wantErr: "no API key"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			endpoint := anthropicEndpoint
			if c.handler != nil {
				srv := httptest.NewServer(c.handler)
				defer srv.Close()
				endpoint = srv.URL + "/messages" // Validate derives /models from this
			}
			p := newAnthropicProvider(endpoint, http.DefaultClient)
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

func TestProviderVendorNames(t *testing.T) {
	if v := newOpenAIProvider("", nil).Vendor(); v != openAIVendor {
		t.Errorf("openai Vendor() = %q", v)
	}
	if v := newAnthropicProvider("", nil).Vendor(); v != anthropicVendor {
		t.Errorf("anthropic Vendor() = %q", v)
	}
}

func TestIsLLMVendor(t *testing.T) {
	for _, v := range []string{anthropicVendor, openAIVendor} {
		if !isLLMVendor(v) {
			t.Errorf("isLLMVendor(%q) = false", v)
		}
	}
	for _, v := range []string{"slack", "github-issues", ""} {
		if isLLMVendor(v) {
			t.Errorf("isLLMVendor(%q) = true", v)
		}
	}
}

// --- #374: platform-key health alerting -------------------------------------

func TestIsBillingOrAuthError(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"auth error", &ProviderError{Vendor: anthropicVendor, StatusCode: 401, Type: "authentication_error", Message: "invalid x-api-key"}, true},
		{"permission error", &ProviderError{Vendor: anthropicVendor, StatusCode: 403, Type: "permission_error", Message: "not allowed"}, true},
		{"credit exhaustion (message-sniffed)", &ProviderError{Vendor: anthropicVendor, StatusCode: 400, Type: "invalid_request_error", Message: "Your credit balance is too low to access the Claude API."}, true},
		{"rate limit — self-resolves, must not alert", &ProviderError{Vendor: anthropicVendor, StatusCode: 429, Type: "rate_limit_error", Message: "rate limited"}, false},
		{"overloaded — self-resolves, must not alert", &ProviderError{Vendor: anthropicVendor, StatusCode: 529, Type: "overloaded_error", Message: "overloaded"}, false},
		{"unrelated invalid_request_error", &ProviderError{Vendor: anthropicVendor, StatusCode: 400, Type: "invalid_request_error", Message: "max_tokens must be positive"}, false},
		{"plain error, not a ProviderError", errors.New("connection reset"), false},
		{"nil", nil, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := isBillingOrAuthError(c.err); got != c.want {
				t.Errorf("isBillingOrAuthError(%v) = %v, want %v", c.err, got, c.want)
			}
		})
	}
}

func TestNoteProviderPlatformResult_AlertsAtThresholdThenStopsRepeating(t *testing.T) {
	var buf bytes.Buffer
	llm := &LLMClient{Logger: slog.New(slog.NewTextHandler(&buf, nil))}
	billingErr := &ProviderError{Vendor: anthropicVendor, StatusCode: 401, Type: "authentication_error", Message: "invalid x-api-key"}

	for i := 0; i < consecutivePlatformFailureThreshold-1; i++ {
		llm.noteProviderPlatformResult(anthropicVendor, billingErr)
		if strings.Contains(buf.String(), "sustained LLM provider failure") {
			t.Fatalf("alerted after %d failures, want silence before threshold %d", i+1, consecutivePlatformFailureThreshold)
		}
	}
	llm.noteProviderPlatformResult(anthropicVendor, billingErr) // crosses the threshold
	if !strings.Contains(buf.String(), "sustained LLM provider failure") {
		t.Fatalf("no alert at threshold %d, log = %s", consecutivePlatformFailureThreshold, buf.String())
	}
	buf.Reset()
	llm.noteProviderPlatformResult(anthropicVendor, billingErr) // one more past threshold
	if strings.Contains(buf.String(), "sustained LLM provider failure") {
		t.Errorf("alerted again past threshold — should log once per outage, not flood; log = %s", buf.String())
	}
}

func TestNoteProviderPlatformResult_RateLimitNeverAlertsOrCounts(t *testing.T) {
	var buf bytes.Buffer
	llm := &LLMClient{Logger: slog.New(slog.NewTextHandler(&buf, nil))}
	rateLimitErr := &ProviderError{Vendor: anthropicVendor, StatusCode: 429, Type: "rate_limit_error", Message: "rate limited"}

	for i := 0; i < consecutivePlatformFailureThreshold*2; i++ {
		llm.noteProviderPlatformResult(anthropicVendor, rateLimitErr)
	}
	if strings.Contains(buf.String(), "sustained LLM provider failure") {
		t.Errorf("rate-limit errors must never alert, however many in a row; log = %s", buf.String())
	}
}

func TestNoteProviderPlatformResult_SuccessResetsCounter(t *testing.T) {
	var buf bytes.Buffer
	llm := &LLMClient{Logger: slog.New(slog.NewTextHandler(&buf, nil))}
	billingErr := &ProviderError{Vendor: anthropicVendor, StatusCode: 401, Type: "authentication_error", Message: "invalid x-api-key"}

	llm.noteProviderPlatformResult(anthropicVendor, billingErr)
	llm.noteProviderPlatformResult(anthropicVendor, nil) // a success in between
	for i := 0; i < consecutivePlatformFailureThreshold-1; i++ {
		llm.noteProviderPlatformResult(anthropicVendor, billingErr)
	}
	if strings.Contains(buf.String(), "sustained LLM provider failure") {
		t.Errorf("a success mid-run should reset the count, so this shouldn't yet cross the threshold; log = %s", buf.String())
	}
}

func TestNoteProviderPlatformResult_NilLoggerNeverPanics(t *testing.T) {
	llm := &LLMClient{} // Logger unset — the zero-config / direct-construction test path
	billingErr := &ProviderError{Vendor: anthropicVendor, StatusCode: 401, Type: "authentication_error", Message: "bad key"}
	for i := 0; i < consecutivePlatformFailureThreshold+2; i++ {
		llm.noteProviderPlatformResult(anthropicVendor, billingErr) // must not panic on nil Logger
	}
}

func TestValidateKey_RoutesAndUnknownVendor(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"data":[]}`))
	}))
	defer srv.Close()
	c := &LLMClient{providers: map[string]LLMProvider{
		openAIVendor: newOpenAIProvider(srv.URL+"/chat/completions", http.DefaultClient),
	}}
	if err := c.validateKey(context.Background(), openAIVendor, "sk-good"); err != nil {
		t.Errorf("validateKey(openai) = %v, want nil", err)
	}
	// Unknown vendor with no registered adapter fails honest (no silent guess).
	if err := c.validateKey(context.Background(), "gemini", "k"); err == nil {
		t.Errorf("validateKey(gemini) = nil, want unregistered-adapter error")
	}
}
