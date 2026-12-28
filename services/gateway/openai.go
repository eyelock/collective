// OpenAI adapter — the second LLMProvider (ADR-0119 §1), mirroring the
// concierge's TS OpenAIProvider so a partner-pinned GPT model runs on the
// gateway invoke path, not just the concierge loop. Chat Completions + function
// calling over net/http (no SDK). Stateless w.r.t. model and credential — both
// arrive per call in LLMRequest — so one instance serves platform, collective,
// and partner-BYOK callers alike.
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
	openAIEndpoint = "https://api.openai.com/v1/chat/completions"
	openAIVendor   = "openai"
)

// openAIProvider implements LLMProvider for OpenAI's Chat Completions API. Holds
// only the transport (endpoint + HTTP client); model and credential are per-call
// inputs, so the same instance serves any key/model.
type openAIProvider struct {
	endpoint string
	http     *http.Client
	// operator marks the operator's own server (llm_server.go): it may need
	// no key, and no saved key is ever sent to it.
	operator bool
}

// newOpenAIProvider builds the adapter, defaulting the endpoint to the real
// Chat Completions API and the transport to a client that waits as long as a
// run may (tests inject an httptest endpoint + client).
func newOpenAIProvider(endpoint string, hc *http.Client) *openAIProvider {
	if endpoint == "" {
		endpoint = openAIEndpoint
	}
	if hc == nil {
		hc = &http.Client{Timeout: modelRunTimeout}
	}
	return &openAIProvider{endpoint: endpoint, http: hc}
}

func (p *openAIProvider) Vendor() string { return openAIVendor }

// authorize adds the bearer key, when there is one.
func authorize(req *http.Request, apiKey string) {
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

// Validate checks a key with a no-spend auth probe: GET /v1/models. The models
// endpoint shares the API base with chat/completions, so derive it from the
// configured endpoint (lets tests point the probe at their httptest server).
func (p *openAIProvider) Validate(ctx context.Context, apiKey string) error {
	// A saved key is not used while the operator's server stands in for
	// OpenAI, so it is not sent there to be checked either.
	if p.operator {
		return fmt.Errorf("this platform sends OpenAI calls to its operator's own model server, so a saved OpenAI key is not used")
	}
	if apiKey == "" {
		return fmt.Errorf("openai: no API key to validate")
	}
	url := strings.TrimSuffix(p.endpoint, "/chat/completions") + "/models"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)
	return probeAuth(p.http, req, openAIVendor)
}

type openAIEmbedReq struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	EncodingFormat string   `json:"encoding_format"`
}

type openAIEmbedResp struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
	Model string `json:"model"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
	} `json:"usage"`
	Error struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

// Embed calls POST /v1/embeddings. The endpoint is derived from the
// configured chat endpoint (same API base, as Validate does) so tests can
// point it at an httptest server. The model's catalogue width is the vendor's
// default size, so no dimensions parameter is sent; the caller checks width.
func (p *openAIProvider) Embed(ctx context.Context, req EmbedRequest) (*EmbedResponse, error) {
	if req.APIKey == "" && !p.operator {
		return nil, fmt.Errorf("openai: no API key for this call")
	}
	if req.Model == "" {
		return nil, fmt.Errorf("openai: no model specified")
	}
	if len(req.Inputs) == 0 {
		return nil, fmt.Errorf("openai: no inputs to embed")
	}
	body, err := json.Marshal(openAIEmbedReq{Model: req.Model, Input: req.Inputs, EncodingFormat: "float"})
	if err != nil {
		return nil, fmt.Errorf("encode openai embeddings request: %w", err)
	}
	url := strings.TrimSuffix(p.endpoint, "/chat/completions") + "/embeddings"
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	authorize(httpReq, req.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai http: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)

	var or openAIEmbedResp
	if err := json.Unmarshal(raw, &or); err != nil {
		return nil, fmt.Errorf("openai embeddings decode (HTTP %d): %w; body: %s", resp.StatusCode, err, string(raw))
	}
	if resp.StatusCode != http.StatusOK || or.Error.Message != "" {
		msg := or.Error.Message
		if msg == "" {
			msg = string(raw)
		}
		return nil, &ProviderError{Vendor: openAIVendor, StatusCode: resp.StatusCode, Type: or.Error.Type, Message: msg}
	}
	if len(or.Data) != len(req.Inputs) {
		return nil, fmt.Errorf("openai returned %d embeddings for %d inputs", len(or.Data), len(req.Inputs))
	}
	vectors := make([][]float32, len(req.Inputs))
	for _, d := range or.Data {
		if d.Index < 0 || d.Index >= len(vectors) || vectors[d.Index] != nil {
			return nil, fmt.Errorf("openai returned a bad embedding index %d", d.Index)
		}
		vectors[d.Index] = d.Embedding
	}
	return &EmbedResponse{Vendor: openAIVendor, Model: or.Model, Vectors: vectors, InputTokens: or.Usage.PromptTokens}, nil
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    string           `json:"content"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
}

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

type openAITool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description,omitempty"`
		Parameters  json.RawMessage `json:"parameters"`
	} `json:"function"`
}

func openAITools(tools []LLMTool) []openAITool {
	if len(tools) == 0 {
		return nil
	}
	out := make([]openAITool, 0, len(tools))
	for _, t := range tools {
		var ot openAITool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		ot.Function.Parameters = t.InputSchema
		if len(ot.Function.Parameters) == 0 {
			ot.Function.Parameters = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		out = append(out, ot)
	}
	return out
}

// openAIHistory renders the tool-use turns as an assistant message carrying
// tool_calls followed by one role=tool message per result.
func openAIHistory(history []LLMTurn) []openAIMessage {
	var out []openAIMessage
	for _, t := range history {
		am := openAIMessage{Role: "assistant", Content: t.Text}
		for _, c := range t.Calls {
			var tc openAIToolCall
			tc.ID, tc.Type = c.ID, "function"
			tc.Function.Name = c.Name
			tc.Function.Arguments = string(c.Input)
			if tc.Function.Arguments == "" {
				tc.Function.Arguments = "{}"
			}
			am.ToolCalls = append(am.ToolCalls, tc)
		}
		out = append(out, am)
		for _, r := range t.Results {
			out = append(out, openAIMessage{Role: "tool", ToolCallID: r.CallID, Content: r.Content})
		}
	}
	return out
}

// openAIReq is the single-shot Chat Completions request. max_completion_tokens
// (not the legacy max_tokens) — the GPT-5 line rejects max_tokens with a 400.
type openAIReq struct {
	Model               string          `json:"model"`
	MaxCompletionTokens int             `json:"max_completion_tokens"`
	Messages            []openAIMessage `json:"messages"`
	Tools               []openAITool    `json:"tools,omitempty"`
	// ToolChoice is set only to "none" (see LLMRequest.NoToolUse).
	ToolChoice string `json:"tool_choice,omitempty"`
}

type openAIResp struct {
	Choices []struct {
		Message struct {
			Content   string           `json:"content"`
			ToolCalls []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
	} `json:"choices"`
	Model string `json:"model"`
	Usage struct {
		PromptTokens        int `json:"prompt_tokens"`
		CompletionTokens    int `json:"completion_tokens"`
		PromptTokensDetails struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
	} `json:"usage"`
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// Complete sends the system prompt + a single user message with the resolved
// model and credential, returning the reply + token usage. Errors propagate
// unchanged so the dispatch wrapper / caller can fail honest. KeySource is left
// to the dispatcher (it owns the who-pays resolution).
func (p *openAIProvider) Complete(ctx context.Context, req LLMRequest) (*LLMResponse, error) {
	if req.APIKey == "" && !p.operator {
		return nil, fmt.Errorf("openai: no API key for this call")
	}
	// No implicit OpenAI default model: the platform tier is Anthropic, so an
	// OpenAI call only reaches here with a resolved model. Fail honest if absent.
	if req.Model == "" {
		return nil, fmt.Errorf("openai: no model specified")
	}
	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultMaxTokens
	}
	userMessage := req.UserMessage
	if userMessage == "" {
		userMessage = "Please respond."
	}
	msgs := make([]openAIMessage, 0, 3)
	// Skills go in their own system message ahead of the persona (ADR-0138):
	// kept distinct from the persona (ADR-0062) and a stable prefix OpenAI's
	// automatic prompt caching can reuse across runs.
	if req.SkillsContext != "" {
		msgs = append(msgs, openAIMessage{Role: "system", Content: req.SkillsContext})
	}
	if req.SystemPrompt != "" {
		msgs = append(msgs, openAIMessage{Role: "system", Content: req.SystemPrompt})
	}
	msgs = append(msgs, openAIMessage{Role: "user", Content: userMessage})
	msgs = append(msgs, openAIHistory(req.History)...)

	oreq := openAIReq{
		Model:               req.Model,
		MaxCompletionTokens: maxTokens,
		Messages:            msgs,
		Tools:               openAITools(req.Tools),
	}
	if req.NoToolUse && len(oreq.Tools) > 0 {
		oreq.ToolChoice = "none"
	}
	body, err := json.Marshal(oreq)
	if err != nil {
		return nil, fmt.Errorf("encode openai request: %w", err)
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, p.endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	authorize(httpReq, req.APIKey)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := p.http.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("openai http: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)

	var or openAIResp
	if err := json.Unmarshal(raw, &or); err != nil {
		return nil, fmt.Errorf("openai decode (HTTP %d): %w; body: %s", resp.StatusCode, err, string(raw))
	}
	if resp.StatusCode != http.StatusOK || or.Error.Message != "" {
		msg := or.Error.Message
		if msg == "" {
			msg = string(raw)
		}
		return nil, fmt.Errorf("openai %d: %s", resp.StatusCode, msg)
	}
	if len(or.Choices) == 0 || (or.Choices[0].Message.Content == "" && len(or.Choices[0].Message.ToolCalls) == 0 && !req.NoToolUse) {
		return nil, fmt.Errorf("openai returned empty content")
	}
	var toolCalls []LLMToolCall
	for _, tc := range or.Choices[0].Message.ToolCalls {
		toolCalls = append(toolCalls, LLMToolCall{ID: tc.ID, Name: tc.Function.Name, Input: json.RawMessage(tc.Function.Arguments)})
	}

	// Bucket mapping (ADR-0117): OpenAI's prompt_tokens INCLUDES the cached
	// subset (cached_tokens), unlike Anthropic's input_tokens which excludes it.
	// Subtract so the input bucket is uncached-only and the cached tokens price
	// at the cache-read rate alone — billing them at input+read double counts.
	cached := or.Usage.PromptTokensDetails.CachedTokens
	uncached := or.Usage.PromptTokens - cached
	if uncached < 0 {
		uncached = 0
	}
	// Some OpenAI-compatible servers name no model in the reply; the ledger
	// needs one.
	model := or.Model
	if model == "" {
		model = req.Model
	}
	return &LLMResponse{
		Vendor:    openAIVendor,
		ToolCalls: toolCalls,
		Text:      or.Choices[0].Message.Content,
		Model:     model,
		Tokens: LLMTokenUsage{
			Input:     uncached,
			CacheRead: cached,
			Output:    or.Usage.CompletionTokens,
			Total:     or.Usage.PromptTokens + or.Usage.CompletionTokens,
		},
	}, nil
}
