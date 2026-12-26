// Anthropic adapter — the first LLMProvider implementation (ADR-0119 §1).
//
// No SDK dependency — net/http is enough for the Messages API. Only this file
// knows the Anthropic wire shape; the dispatch wrapper (provider.go) and the
// rest of the gateway stay vendor-portable. The adapter is stateless w.r.t.
// model and credential — both arrive per call in LLMRequest — so one instance
// serves every caller, platform-key or partner-BYOK alike.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	anthropicEndpoint = "https://api.anthropic.com/v1/messages"
	anthropicVersion  = "2023-06-01"
	defaultModel      = "claude-haiku-4-5"
	defaultMaxTokens  = 1024
	anthropicVendor   = "anthropic"
)

// LLMTokenUsage carries the four billed token buckets (ADR-0117): regular input,
// 5-min cache write, cache read, and output. Each is priced differently, so the
// ledger keeps them apart rather than collapsing to a single input figure.
type LLMTokenUsage struct {
	Input      int `json:"input_tokens"`
	CacheWrite int `json:"cache_write_tokens"`
	CacheRead  int `json:"cache_read_tokens"`
	Output     int `json:"output_tokens"`
	Total      int `json:"total_tokens"`
}

type LLMResponse struct {
	Vendor string        `json:"vendor"`
	Text   string        `json:"text"`
	Model  string        `json:"model"`
	Tokens LLMTokenUsage `json:"tokens"`
	// KeySource records which key paid for this call (ADR-0119 §3):
	// platform | collective | partner. The resolver stamps it; the ledger
	// carries it for ADR-0118 §4's BYOK exclusion. Empty → 'platform' at insert.
	KeySource string `json:"key_source"`
	// RoutedSkillID/RoutingEvalID/RoutingDial (ADR-0159 slice 1, issue #500)
	// carry the resolver's skill-routing trace forward to emitLLMUsage — set
	// only when the skill-routing tier actually chose this dispatch's model.
	RoutedSkillID string `json:"routed_skill_id,omitempty"`
	RoutingEvalID string `json:"routing_eval_id,omitempty"`
	RoutingDial   string `json:"routing_dial,omitempty"`
	// CounterfactualVendor/Model (ADR-0159 §6, issue #505) carry forward what
	// the Static ladder would have resolved to had routing not won — the
	// pricing counterfactual a projected saving is computed against. Set only
	// alongside RoutedSkillID.
	CounterfactualVendor string `json:"counterfactual_vendor,omitempty"`
	CounterfactualModel  string `json:"counterfactual_model,omitempty"`
	// ToolCalls are the tool uses the model asked for on THIS call; empty on a
	// final answer. Calls is set only by the bounded tool loop (tool_loop.go):
	// one entry per model call, each with its own token usage, so every call
	// gets its own ledger row. Tokens on the loop's response is their sum.
	ToolCalls []LLMToolCall `json:"tool_calls,omitempty"`
	Calls     []LLMResponse `json:"calls,omitempty"`
}

// anthropicProvider implements LLMProvider for Anthropic's Messages API. It
// holds only the transport (endpoint + HTTP client); the model and credential
// are per-call inputs, so the same instance serves any key/model.
type anthropicProvider struct {
	endpoint string
	http     *http.Client
}

// newAnthropicProvider builds the adapter, defaulting the endpoint to the real
// Messages API and the transport to a client that waits as long as a run may
// (the test/dev paths inject an httptest endpoint + client).
func newAnthropicProvider(endpoint string, hc *http.Client) *anthropicProvider {
	if endpoint == "" {
		endpoint = anthropicEndpoint
	}
	if hc == nil {
		hc = &http.Client{Timeout: modelRunTimeout}
	}
	return &anthropicProvider{endpoint: endpoint, http: hc}
}

func (p *anthropicProvider) Vendor() string { return anthropicVendor }

// Embed: Anthropic has no embeddings API.
func (p *anthropicProvider) Embed(context.Context, EmbedRequest) (*EmbedResponse, error) {
	return nil, errEmbeddingsUnsupported
}

// Validate checks a key with a no-spend auth probe: GET /v1/models. The models
// endpoint shares the API base with /messages, so derive it from the configured
// endpoint (lets tests point the probe at their httptest server).
func (p *anthropicProvider) Validate(ctx context.Context, apiKey string) error {
	if apiKey == "" {
		return fmt.Errorf("anthropic: no API key to validate")
	}
	url := strings.TrimSuffix(p.endpoint, "/messages") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("x-api-key", apiKey)
	req.Header.Set("anthropic-version", anthropicVersion)
	return probeAuth(p.http, req, anthropicVendor)
}

// anthropicMessage content is a plain string for text turns, or an array of
// content blocks (text / tool_use / tool_result) on tool-use turns.
type anthropicMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   string          `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
}

// anthropicHistory renders the tool-use turns as assistant (text + tool_use)
// and user (tool_result) messages.
func anthropicHistory(history []LLMTurn) []anthropicMessage {
	var out []anthropicMessage
	for _, t := range history {
		var a []anthropicBlock
		if t.Text != "" {
			a = append(a, anthropicBlock{Type: "text", Text: t.Text})
		}
		for _, c := range t.Calls {
			in := c.Input
			if len(in) == 0 {
				in = json.RawMessage("{}")
			}
			a = append(a, anthropicBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: in})
		}
		var r []anthropicBlock
		for _, res := range t.Results {
			r = append(r, anthropicBlock{Type: "tool_result", ToolUseID: res.CallID, Content: res.Content, IsError: res.IsError})
		}
		out = append(out, anthropicMessage{Role: "assistant", Content: a}, anthropicMessage{Role: "user", Content: r})
	}
	return out
}

type anthropicReq struct {
	Model     string `json:"model"`
	MaxTokens int    `json:"max_tokens"`
	// System is either a plain string (persona only) or an array of text blocks
	// (ADR-0138 skills injection) — the Messages API accepts both. The array form
	// puts the stable skills block first with cache_control so the skills prefix
	// is prompt-cached across runs, softening Sovereign's per-run token cost.
	System   any                `json:"system,omitempty"`
	Messages []anthropicMessage `json:"messages"`
	Tools    []anthropicTool    `json:"tools,omitempty"`
	// ToolChoice is set only to {"type":"none"} (see LLMRequest.NoToolUse).
	ToolChoice *anthropicToolChoice `json:"tool_choice,omitempty"`
}

type anthropicToolChoice struct {
	Type string `json:"type"`
}

// anthropicSystemBlock is one structured system block. cache_control marks the
// skills prefix as an ephemeral cache breakpoint (ADR-0138 cost softening).
type anthropicSystemBlock struct {
	Type         string                 `json:"type"`
	Text         string                 `json:"text"`
	CacheControl *anthropicCacheControl `json:"cache_control,omitempty"`
}

type anthropicCacheControl struct {
	Type string `json:"type"`
}

// anthropicSystem composes the system field: a plain persona string when no
// skills are injected, else [skills (cached), persona] so the skills form a
// stable cacheable prefix kept distinct from the persona (ADR-0062).
func anthropicSystem(persona, skillsContext string) any {
	if skillsContext == "" {
		return persona
	}
	blocks := []anthropicSystemBlock{
		{Type: "text", Text: skillsContext, CacheControl: &anthropicCacheControl{Type: "ephemeral"}},
	}
	if persona != "" {
		blocks = append(blocks, anthropicSystemBlock{Type: "text", Text: persona})
	}
	return blocks
}

type anthropicResp struct {
	Type    string `json:"type"`
	Content []struct {
		Type  string          `json:"type"`
		Text  string          `json:"text"`
		ID    string          `json:"id"`
		Name  string          `json:"name"`
		Input json.RawMessage `json:"input"`
	} `json:"content"`
	Model string `json:"model"`
	Usage struct {
		InputTokens              int `json:"input_tokens"`
		OutputTokens             int `json:"output_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		CacheReadInputTokens     int `json:"cache_read_input_tokens"`
	} `json:"usage"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// Complete sends the system prompt + a single user message with the resolved
// model and credential, returning the reply + token usage. Errors propagate
// unchanged so the dispatch wrapper / caller can fall back cleanly. KeySource
// is left to the dispatcher (it owns the who-pays resolution).
func (p *anthropicProvider) Complete(ctx context.Context, req LLMRequest) (*LLMResponse, error) {
	if req.APIKey == "" {
		return nil, fmt.Errorf("anthropic: no API key for this call")
	}
	model := req.Model
	if model == "" {
		model = defaultModel
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	userMessage := req.UserMessage
	if userMessage == "" {
		userMessage = "Please respond."
	}
	areq := anthropicReq{
		Model:     model,
		MaxTokens: maxTokens,
		System:    anthropicSystem(req.SystemPrompt, req.SkillsContext),
		Messages:  append([]anthropicMessage{{Role: "user", Content: userMessage}}, anthropicHistory(req.History)...),
		Tools:     anthropicTools(req.Tools),
	}
	if req.NoToolUse && len(areq.Tools) > 0 {
		areq.ToolChoice = &anthropicToolChoice{Type: "none"}
	}
	body, err := json.Marshal(areq)
	if err != nil {
		return nil, fmt.Errorf("encode anthropic request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("x-api-key", req.APIKey)
	httpReq.Header.Set("anthropic-version", anthropicVersion)
	httpReq.Header.Set("content-type", "application/json")

	resp, err := p.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("anthropic http: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)

	var ar anthropicResp
	if err := json.Unmarshal(raw, &ar); err != nil {
		return nil, fmt.Errorf("anthropic decode (HTTP %d): %w; body: %s", resp.StatusCode, err, string(raw))
	}
	if ar.Type == "error" || resp.StatusCode != http.StatusOK {
		msg := ar.Error.Message
		if msg == "" {
			msg = string(raw)
		}
		return nil, &ProviderError{Vendor: anthropicVendor, StatusCode: resp.StatusCode, Type: ar.Error.Type, Message: msg}
	}
	var text strings.Builder
	var toolCalls []LLMToolCall
	for _, b := range ar.Content {
		switch b.Type {
		case "text":
			text.WriteString(b.Text)
		case "tool_use":
			toolCalls = append(toolCalls, LLMToolCall{ID: b.ID, Name: b.Name, Input: b.Input})
		}
	}
	if text.Len() == 0 && len(toolCalls) == 0 && !req.NoToolUse {
		return nil, fmt.Errorf("anthropic returned empty content")
	}

	return &LLMResponse{
		Vendor:    anthropicVendor,
		Text:      text.String(),
		ToolCalls: toolCalls,
		Model:     ar.Model,
		Tokens: LLMTokenUsage{
			Input:      ar.Usage.InputTokens,
			CacheWrite: ar.Usage.CacheCreationInputTokens,
			CacheRead:  ar.Usage.CacheReadInputTokens,
			Output:     ar.Usage.OutputTokens,
			Total:      ar.Usage.InputTokens + ar.Usage.OutputTokens,
		},
	}, nil
}

func anthropicTools(tools []LLMTool) []anthropicTool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]anthropicTool, 0, len(tools))
	for _, t := range tools {
		schema := t.InputSchema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, anthropicTool{Name: t.Name, Description: t.Description, InputSchema: schema})
	}
	return out
}

// extractUserMessage pulls a sensible "user prompt" out of an interaction's
// payload. Looks for common keys in order; if none match, falls back to the
// raw JSON. Pure function — see main_test.go.
func extractUserMessage(payload json.RawMessage) string {
	if len(payload) == 0 {
		return ""
	}
	var m map[string]any
	if err := json.Unmarshal(payload, &m); err != nil {
		// Not a JSON object — return raw string view.
		return string(payload)
	}
	for _, k := range []string{"query", "question", "text", "input", "message", "prompt"} {
		if v, ok := m[k].(string); ok && v != "" {
			return v
		}
	}
	// No obvious key — give the model the full payload so it has context.
	b, _ := json.Marshal(m)
	return string(b)
}
