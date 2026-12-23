// Partner-hosted runtime invocation (ADR-0026 + ADR-0032; the outbound contract
// in ADR-0026 and ADR-0038).
//
// When an agent executes on the Partner's own infrastructure, the gateway mints
// a short-lived collective-signed call-token, POSTs the invocation to the
// runtime's /v1/invoke, and maps the response (incl. the contract's non-2xx →
// status rules) back into the platform's interaction outcome. The runtime
// verifies the call-token against the collective's published JWKS — no shared
// secret, no forwarded user JWT (FR62, NFR9).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/outbound"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
)

const (
	runtimeInvokePath = "/v1/invoke"
	runtimeDefaultTTL = 60 * time.Second
)

// ---- contract wire types ---------------------------------------------------

type invokeCaller struct {
	PartnerID      string `json:"partner_id"`
	Username       string `json:"username"`
	CollectiveID   string `json:"collective_id"`
	CollectiveSlug string `json:"collective_slug"`
}

type invokeContext struct {
	InteractionID string `json:"interaction_id"`
	OccurredAt    string `json:"occurred_at"`
	MaxTokensHint int    `json:"max_tokens_hint,omitempty"`
	TraceID       string `json:"trace_id,omitempty"`
}

type invokeRequest struct {
	RequestID       string        `json:"request_id"`
	AgentID         string        `json:"agent_id"`
	AgentName       string        `json:"agent_name"`
	EngagementLevel string        `json:"engagement_level"`
	Caller          invokeCaller  `json:"caller"`
	Payload         any           `json:"payload"`
	Context         invokeContext `json:"context"`
}

type invokeUsage struct {
	Model        string  `json:"model"`
	InputTokens  int     `json:"input_tokens"`
	OutputTokens int     `json:"output_tokens"`
	CostUSD      float64 `json:"cost_usd"`
	DurationMs   int     `json:"duration_ms"`
}

type invokeResponse struct {
	Status     string         `json:"status"`
	Result     map[string]any `json:"result"`
	Usage      invokeUsage    `json:"usage"`
	Safeguards map[string]any `json:"safeguards"`
	Extensions map[string]any `json:"extensions"`
}

// runtimeInvoker is the seam handleInteract depends on so its dispatch fork is
// unit-testable with a fake (no real HTTP / Partner runtime). *partnerRuntimeClient
// is the production implementation.
type runtimeInvoker interface {
	Invoke(ctx context.Context, runtimeURL string, req invokeRequest, ttl time.Duration) (invokeResponse, string, error)
}

// partnerRuntimeClient mints call-tokens + invokes Partner-hosted runtimes.
type partnerRuntimeClient struct {
	signer *auth.Signer
	http   *http.Client
}

func newPartnerRuntimeClient(signer *auth.Signer, timeout time.Duration) *partnerRuntimeClient {
	if timeout <= 0 {
		timeout = 30 * time.Second // contract default
	}
	return &partnerRuntimeClient{signer: signer, http: outbound.Client(timeout)}
}

// Invoke runs req against the Partner runtime at runtimeURL. It returns the
// parsed response plus the platform-facing interaction status; a transport
// error / timeout is returned as ("timeout", err) so the caller records it.
//
// Status mapping (the outbound contract):
//
//	transport err / timeout → "timeout"
//	401/403                 → "denied:partner_auth"
//	402                     → "denied:partner_payment"
//	429                     → "rate_limited"
//	5xx / unparseable body  → "error"
//	2xx, safeguards absent   → "error"  (FR35/36/37 wrapping is mandatory)
//	2xx, ok                 → the runtime's own status (default "ok")
func (c *partnerRuntimeClient) Invoke(ctx context.Context, runtimeURL string, req invokeRequest, ttl time.Duration) (invokeResponse, string, error) {
	if ttl <= 0 {
		ttl = runtimeDefaultTTL
	}
	aud := strings.TrimRight(runtimeURL, "/") + runtimeInvokePath
	token, err := c.signer.Mint(auth.CallTokenClaims{
		RequestID:       req.RequestID,
		CollectiveID:    req.Caller.CollectiveID,
		CollectiveSlug:  req.Caller.CollectiveSlug,
		CallerPartnerID: req.Caller.PartnerID,
		CallerUsername:  req.Caller.Username,
		AgentID:         req.AgentID,
		EngagementLevel: req.EngagementLevel,
	}, aud, ttl)
	if err != nil {
		return invokeResponse{}, "error", fmt.Errorf("mint call-token: %w", err)
	}

	body, err := json.Marshal(req)
	if err != nil {
		return invokeResponse{}, "error", err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, aud, bytes.NewReader(body))
	if err != nil {
		return invokeResponse{}, "error", err
	}
	httpReq.Header.Set("Authorization", "Bearer "+token)
	httpReq.Header.Set("Content-Type", "application/json")

	resp, err := c.http.Do(httpReq)
	if err != nil {
		return invokeResponse{}, "timeout", err // network blip / deadline
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<10)) // cap error bodies at 4KB per contract

	switch {
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return invokeResponse{}, "denied:partner_auth", nil
	case resp.StatusCode == http.StatusPaymentRequired:
		return invokeResponse{}, "denied:partner_payment", nil
	case resp.StatusCode == http.StatusTooManyRequests:
		return invokeResponse{}, "rate_limited", nil
	case resp.StatusCode >= 500:
		return invokeResponse{}, "error", fmt.Errorf("runtime %d: %s", resp.StatusCode, raw)
	case resp.StatusCode != http.StatusOK:
		return invokeResponse{}, "error", fmt.Errorf("runtime %d", resp.StatusCode)
	}

	var ir invokeResponse
	if err := json.Unmarshal(raw, &ir); err != nil {
		return invokeResponse{}, "error", fmt.Errorf("runtime response decode: %w", err)
	}
	// FR35/36/37: even Partner-hosted agents must carry the safety envelope.
	if len(ir.Safeguards) == 0 {
		return invokeResponse{}, "error", fmt.Errorf("runtime response missing required safeguards")
	}
	if ir.Status == "" {
		ir.Status = "ok"
	}
	return ir, ir.Status, nil
}

// ---- pure helpers (seam-tested) --------------------------------------------

// buildInvokeRequest assembles the outbound contract request from the verified
// caller + resolved agent + the interaction. Pure — no I/O.
func buildInvokeRequest(collectiveID, collectiveSlug, callerID, callerUsername, interactionID string, agent registryAgent, req apitypes.InteractRequest) invokeRequest {
	return invokeRequest{
		RequestID:       interactionID,
		AgentID:         agent.ID,
		AgentName:       agent.Name,
		EngagementLevel: req.EngagementLevel,
		Caller: invokeCaller{
			PartnerID:      callerID,
			Username:       callerUsername,
			CollectiveID:   collectiveID,
			CollectiveSlug: collectiveSlug,
		},
		Payload: req.Payload,
		Context: invokeContext{
			InteractionID: interactionID,
			OccurredAt:    time.Now().UTC().Format(time.RFC3339Nano),
		},
	}
}

// runtimeResponsePayload renders a Partner-runtime invokeResponse into the
// interaction's response_payload, mirroring the local LLM path's shape (the
// agent's result fields + a `model` + a `tokens` breakdown) so the meter,
// logger, and billing projections need no Partner-runtime special case. The
// runtime additionally reports cost + duration, which we surface alongside.
// Pure — no I/O.
func runtimeResponsePayload(ir invokeResponse, responseField string) json.RawMessage {
	if responseField == "" {
		responseField = "answer"
	}
	out := map[string]any{}
	// The runtime's own result fields (e.g. {answer: "..."}) come first so the
	// agent controls its response shape; platform usage fields are layered on.
	for k, v := range ir.Result {
		out[k] = v
	}
	// Guarantee the configured response_field exists even if the runtime named
	// its output differently, so existing clients keep reading {result:{<field>}}.
	if _, ok := out[responseField]; !ok && ir.Result != nil {
		if v, ok := ir.Result["result"]; ok {
			out[responseField] = v
		}
	}
	// pending_id belongs to the approval gate, which adds it itself
	// (mergePendingID); a runtime's result does not carry it.
	delete(out, "pending_id")
	out["model"] = ir.Usage.Model
	out["tokens"] = map[string]int{
		"input_tokens":  ir.Usage.InputTokens,
		"output_tokens": ir.Usage.OutputTokens,
		"total_tokens":  ir.Usage.InputTokens + ir.Usage.OutputTokens,
	}
	out["cost_usd"] = ir.Usage.CostUSD
	out["duration_ms"] = ir.Usage.DurationMs
	// The runtime's self-attested safeguards (presence enforced by Invoke per
	// FR35/36/37) are surfaced for transparency/audit. The gateway's own
	// authoritative safeguards envelope is attached separately (see dispatch).
	if len(ir.Safeguards) > 0 {
		out["runtime_safeguards"] = ir.Safeguards
	}
	b, _ := json.Marshal(out)
	return b
}
