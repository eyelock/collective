// LLM provider dispatch (ADR-0119 §1) — the vendor-agnostic seam in front of
// the per-vendor adapters (llm.go is the first, Anthropic). The dispatcher
// selects the adapter for a resolved vendor, owns shared concerns (timeout,
// NFR26 retry), and is the gateway's single LLM entry point. The two-axis
// resolution — which (vendor, model) and whose key — layers on top in the
// dispatch resolver (ADR-0119 §3); this file is the floor it builds on.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// key_source values (ADR-0119 §3) — which key paid the resolved vendor. Stamped
// on LLMResponse and carried to the llm_usage ledger for ADR-0118 §4.
const (
	keySourcePlatform   = "platform"
	keySourceCollective = "collective"
	keySourcePartner    = "partner"
)

// LLMRequest is the vendor-agnostic input to one single-shot completion
// (ADR-0119 §1): the resolved model + credential plus the prompt. Tools are
// optional: with none it is a single shot; an agent answer given a toolSet runs
// the bounded loop in tool_loop.go (collective #989).
type LLMRequest struct {
	Model        string
	APIKey       string
	SystemPrompt string
	// SkillsContext is the composed, delimited Sovereign-skills section (ADR-0138),
	// kept SEPARATE from the persona SystemPrompt (ADR-0062: injected context, not
	// baked into the persona). Adapters place it as a distinct, stable system block
	// ahead of the persona so it forms a prompt-cacheable prefix. Empty → no skills.
	SkillsContext string
	UserMessage   string
	MaxTokens     int
	// Tools are the tool definitions offered to the model (empty → a plain
	// single-shot completion). History is the earlier tool-use turns of this
	// answer (the bounded loop in tool_loop.go builds it), replayed after the
	// user message so the model sees its own calls and their results.
	Tools   []LLMTool
	History []LLMTurn
	// NoToolUse keeps Tools in the request (the history holds tool_use blocks,
	// which the Anthropic API rejects without definitions) but forbids the model
	// to call one: tool_choice "none". The loop sets it on its last allowed call.
	// An empty reply is then valid, not an adapter error.
	NoToolUse bool
}

// ProviderError carries a vendor's structured error classification (its
// error.type, e.g. Anthropic's "authentication_error"/"rate_limit_error")
// instead of flattening it into a message string — so callers can distinguish
// a sustained, operator-actionable failure (billing exhaustion, auth) from a
// transient, self-resolving one (rate limits, overload) without parsing text
// (#374). Vendors that don't classify errors can leave Type empty.
type ProviderError struct {
	Vendor     string
	StatusCode int
	Type       string
	Message    string
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("%s %d: %s", e.Vendor, e.StatusCode, e.Message)
}

// isBillingOrAuthError reports whether err is the operator-actionable class of
// provider failure #374 wants alerted on — billing exhaustion or auth/permission
// errors, which mean the platform key itself is broken and every call fails
// until a human intervenes. Rate limits and overloads are deliberately excluded:
// they're expected under load and self-resolve, so counting them would page an
// operator for normal traffic spikes.
func isBillingOrAuthError(err error) bool {
	var pe *ProviderError
	if !errors.As(err, &pe) {
		return false
	}
	switch pe.Type {
	case "authentication_error", "permission_error":
		return true
	}
	// Anthropic has no dedicated error.type for credit exhaustion — it comes back
	// as invalid_request_error (400) with this phrase in the message.
	return strings.Contains(strings.ToLower(pe.Message), "credit balance")
}

// LLMProvider is one vendor's adapter behind the ADR-0119 §1 contract. Shared
// concerns (timeout, NFR26 retry) live in the LLMClient dispatch wrapper; an
// adapter knows only its vendor's wire shape.
type LLMProvider interface {
	Complete(ctx context.Context, req LLMRequest) (*LLMResponse, error)
	// Validate runs a cheap, no-spend auth probe (a models-list GET) so a BYOK
	// key can be checked at save time, gateway-side where it's decrypted —
	// nil when the vendor accepts the key, a readable error when it rejects it.
	Validate(ctx context.Context, apiKey string) error
	// Embed turns text into vectors with one embedding model (RAG wave 1,
	// collective #991). A vendor with no embeddings API returns
	// errEmbeddingsUnsupported. Shared concerns and metering live in the
	// dispatcher and server, as for Complete.
	Embed(ctx context.Context, req EmbedRequest) (*EmbedResponse, error)
	Vendor() string
}

// errEmbeddingsUnsupported is returned by an adapter whose vendor has no
// embeddings API.
var errEmbeddingsUnsupported = errors.New("embeddings are not supported by this vendor")

// EmbedRequest is the vendor-agnostic input to one embeddings call: the
// resolved model + credential plus the texts to embed.
type EmbedRequest struct {
	Model  string
	APIKey string
	Inputs []string
}

// EmbedResponse carries one vector per input, in input order, and the tokens
// the vendor billed. Embeddings have only an input bucket (ADR-0117).
type EmbedResponse struct {
	Vendor      string
	Model       string
	Vectors     [][]float32
	InputTokens int
	// KeySource records which key paid (ADR-0119 §3); the server stamps it.
	KeySource string
}

// isLLMVendor reports whether a vendor/adapter_type is an LLM-key family
// (ADR-0119) — the adapters that carry a validatable BYOK key.
func isLLMVendor(v string) bool {
	return v == anthropicVendor || v == openAIVendor
}

// probeAuth runs an auth-only GET and maps the outcome to a validate verdict:
// nil on 2xx, a readable error otherwise (preferring the vendor's error.message,
// falling back to the raw body). Shared by every adapter's Validate.
func probeAuth(hc *http.Client, req *http.Request, vendor string) error {
	resp, err := hc.Do(req)
	if err != nil {
		return fmt.Errorf("%s http: %w", vendor, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	raw, _ := io.ReadAll(resp.Body)
	var e struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	_ = json.Unmarshal(raw, &e)
	msg := e.Error.Message
	if msg == "" {
		msg = strings.TrimSpace(string(raw))
	}
	return fmt.Errorf("%s %d: %s", vendor, resp.StatusCode, msg)
}

// validateKey runs the vendor adapter's auth probe for a key — the gateway-side
// BYOK validation. The key is never sent to the concierge (ADR-0119).
func (c *LLMClient) validateKey(ctx context.Context, vendor, apiKey string) error {
	p, err := c.provider(vendor)
	if err != nil {
		return err
	}
	return p.Validate(ctx, apiKey)
}

// LLMClient is the dispatch wrapper (ADR-0119 §1). The platform-tier vendor /
// model / credential live here — the what-runs floor and the who-pays floor of
// the two resolution chains (ADR-0119 §3). Per-agent and per-collective model
// pins and partner-BYOK keys are layered on by the dispatch resolver, which
// calls dispatch() directly with resolved values.
//
// Available() reports whether the PLATFORM key is configured — the dev/canned
// branch. Endpoint/HTTP are the Anthropic adapter's transport, kept on the
// client so tests and zero-config construction can inject an httptest server.
type LLMClient struct {
	APIKey    string // platform key (Available() + the who-pays platform tier)
	Model     string // platform default model (the what-runs platform tier)
	Vendor    string // platform default vendor (empty → anthropic)
	Endpoint  string // Anthropic endpoint override (tests/dev)
	HTTP      *http.Client
	providers map[string]LLMProvider // vendor → adapter

	// openAIServer is the operator's OpenAI-compatible server standing in for
	// the openai vendor, "" when unset; openAIServerKey is its key, if it wants
	// one. Both are set by useOpenAIServer only.
	openAIServer    string
	openAIServerKey string

	// Logger + the counter below back #374's platform-key health alerting. The
	// platform key is collective-level infrastructure (unlike a partner's own
	// BYOK key), so sustained failures on it are an operator concern. Logger is
	// nil-safe — unset (e.g. in unit tests constructing LLMClient directly)
	// means no alerting, not a panic.
	Logger                      *slog.Logger
	alertMu                     sync.Mutex
	consecutivePlatformFailures int
}

// consecutivePlatformFailureThreshold is N in "N consecutive billing/auth
// failures on the platform key" (#374's detection scope note). Logs once, at
// the threshold crossing — not on every failure after it — so a sustained
// outage produces one alert to act on, not a flood.
const consecutivePlatformFailureThreshold = 3

// noteProviderPlatformResult updates the consecutive-failure counter after a
// PLATFORM-key call and logs ERROR the moment the threshold is crossed. Any
// success, or any non-billing/auth failure (rate limit, transient network
// error), resets the counter — only a genuinely sustained billing/auth outage
// alerts. Call only for platform-key calls (see agent_invoke.go); a partner's
// own bad BYOK key must never trip this.
func (c *LLMClient) noteProviderPlatformResult(vendor string, err error) {
	c.alertMu.Lock()
	defer c.alertMu.Unlock()
	if err == nil || !isBillingOrAuthError(err) {
		c.consecutivePlatformFailures = 0
		return
	}
	c.consecutivePlatformFailures++
	if c.consecutivePlatformFailures == consecutivePlatformFailureThreshold && c.Logger != nil {
		c.Logger.Error("sustained LLM provider failure on platform key — AI provider degraded",
			"vendor", vendor, "consecutive_failures", c.consecutivePlatformFailures, "err", err)
	}
}

func NewLLMClient(apiKey, model string) *LLMClient {
	if model == "" {
		model = defaultModel
	}
	c := &LLMClient{
		APIKey:   apiKey,
		Model:    model,
		Vendor:   anthropicVendor,
		Endpoint: anthropicEndpoint,
		HTTP:     &http.Client{Timeout: 30 * time.Second},
	}
	c.providers = map[string]LLMProvider{
		anthropicVendor: newAnthropicProvider(c.Endpoint, c.HTTP),
		openAIVendor:    newOpenAIProvider(openAIEndpoint, c.HTTP),
	}
	return c
}

// Available reports whether the platform has a key configured — the gateway
// branches into the canned dev fallback when it doesn't.
func (c *LLMClient) Available() bool {
	return c != nil && c.APIKey != ""
}

func (c *LLMClient) platformVendor() string {
	if c != nil && c.Vendor != "" {
		return c.Vendor
	}
	return anthropicVendor
}

// provider returns the adapter for vendor, lazily building the Anthropic one
// from the client's endpoint/http when the registry is unset — the direct
// &LLMClient{...} construction path used by tests and zero-config callers.
func (c *LLMClient) provider(vendor string) (LLMProvider, error) {
	if vendor == "" {
		vendor = c.platformVendor()
	}
	if p, ok := c.providers[vendor]; ok {
		return p, nil
	}
	if vendor == anthropicVendor {
		return newAnthropicProvider(c.Endpoint, c.HTTP), nil
	}
	return nil, fmt.Errorf("no LLM adapter registered for vendor %q", vendor)
}

// dispatch selects the vendor adapter and runs one completion. The shared
// timeout/retry wrapper (NFR26) belongs here, around the adapter call — a
// single home for every vendor rather than per adapter.
func (c *LLMClient) dispatch(ctx context.Context, vendor string, req LLMRequest) (*LLMResponse, error) {
	p, err := c.provider(vendor)
	if err != nil {
		return nil, err
	}
	return p.Complete(ctx, req)
}

// embed selects the vendor adapter and runs one embeddings call.
func (c *LLMClient) embed(ctx context.Context, vendor string, req EmbedRequest) (*EmbedResponse, error) {
	p, err := c.provider(vendor)
	if err != nil {
		return nil, err
	}
	return p.Embed(ctx, req)
}

// Complete runs one platform-key completion: platform vendor + platform model +
// platform key. This is the default path; the two-axis resolver (ADR-0119 §3)
// calls dispatch() directly with resolved (vendor, model, key) and sets the
// matching KeySource.
func (c *LLMClient) Complete(ctx context.Context, systemPrompt, skillsContext, userMessage string) (*LLMResponse, error) {
	if !c.Available() {
		return nil, fmt.Errorf("LLM unavailable: no API key configured")
	}
	resp, err := c.dispatch(ctx, c.platformVendor(), LLMRequest{
		Model:         c.Model,
		APIKey:        c.APIKey,
		SystemPrompt:  systemPrompt,
		SkillsContext: skillsContext,
		UserMessage:   userMessage,
		MaxTokens:     defaultMaxTokens,
	})
	if err != nil {
		return nil, err
	}
	resp.KeySource = keySourcePlatform
	return resp, nil
}
