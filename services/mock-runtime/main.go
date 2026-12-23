// mock-runtime — a stand-in Partner-hosted agent runtime for E2E + local dev.
//
// It is the verifier half of ADR-0026/0038: the gateway mints a short-lived
// collective-signed call-token and POSTs an invocation to /v1/invoke; this
// service VERIFIES that token against the gateway's published JWKS (no shared
// secret, no forwarded user JWT) and returns a canned invokeResponse that
// carries the mandatory safeguards envelope (FR35/36/37). A real Partner
// runtime would run the agent here; the mock proves the contract round-trips.
//
// Config (env):
//
//	MOCK_RUNTIME_PORT        listen port (default 7600)
//	MOCK_RUNTIME_PUBLIC_URL  this runtime's externally-reachable base URL,
//	                         used to derive the call-token audience it requires
//	                         (default http://localhost:<port>)
//	GATEWAY_JWKS_URL         the collective's published JWKS
//	                         (default http://localhost:7100/v1/.well-known/jwks.json)
//	GATEWAY_ISSUER           optional expected call-token issuer; empty skips the
//	                         issuer check (signature + audience + exp still apply)
package main

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwk"

	"github.com/eyelock/collective/libs/auth"
)

const invokePath = "/v1/invoke"

// ---- contract wire types (mirror the outbound contract) -------------

type invokeCaller struct {
	PartnerID      string `json:"partner_id"`
	Username       string `json:"username"`
	CollectiveID   string `json:"collective_id"`
	CollectiveSlug string `json:"collective_slug"`
}

type invokeRequest struct {
	RequestID       string         `json:"request_id"`
	AgentID         string         `json:"agent_id"`
	AgentName       string         `json:"agent_name"`
	EngagementLevel string         `json:"engagement_level"`
	Caller          invokeCaller   `json:"caller"`
	Payload         any            `json:"payload"`
	Context         map[string]any `json:"context"`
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
	Extensions map[string]any `json:"extensions,omitempty"`
}

// mockServer holds the verification context. Constructed once at startup with a
// primed JWKS so /v1/invoke verifies locally with no per-request IdP round-trip.
type mockServer struct {
	logger   *slog.Logger
	keys     jwk.Set
	issuer   string // optional expected call-token iss
	audience string // required call-token aud (this runtime's invoke URL)
}

// handleInvoke verifies the call-token then returns the canned response. The
// verification + response shaping is the decision logic this service exists to
// exercise; it is unit-tested in main_test.go with a generated Signer.
func (s *mockServer) handleInvoke(w http.ResponseWriter, r *http.Request) {
	raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	claims, errMsg := auth.VerifyCallToken(raw, s.keys, s.issuer, s.audience)
	if errMsg != "" {
		s.logger.Warn("call-token rejected", "err", errMsg)
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "invalid call-token", "detail": errMsg})
		return
	}

	var req invokeRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid invoke body"})
		return
	}

	s.logger.Info("invoke verified",
		"agent_id", req.AgentID, "caller_partner", claims.CallerPartnerID,
		"collective_id", claims.CollectiveID, "engagement_level", claims.EngagementLevel)
	writeJSON(w, http.StatusOK, cannedResponse(req, claims))
}

// cannedResponse builds a deterministic invokeResponse WITH safeguards
// populated (FR35/36/37 — a real Partner runtime must self-attest these; the
// gateway downgrades a safeguard-less 2xx to error). Pure — no I/O.
func cannedResponse(req invokeRequest, claims auth.CallTokenClaims) invokeResponse {
	return invokeResponse{
		Status: "ok",
		Result: map[string]any{
			"answer": "Hello from the Partner-hosted mock runtime. I verified the call-token minted for partner " + claims.CallerPartnerID + ".",
		},
		Usage: invokeUsage{
			Model:        "mock-runtime/echo-1",
			InputTokens:  12,
			OutputTokens: 24,
			CostUSD:      0.0003,
			DurationMs:   7,
		},
		Safeguards: map[string]any{
			"ai_declaration":      "This response is from an AI agent hosted on the Partner's own runtime, not from the Partner directly.",
			"guidance_disclaimer": "This is general guidance only and does not constitute professional advice.",
			"source_attribution": map[string]any{
				"agent":   req.AgentName,
				"runtime": "mock-runtime",
			},
			"escalation_path": map[string]any{
				"method":      "consultancy",
				"description": "Request a consultancy engagement for personalised guidance.",
			},
		},
		Extensions: map[string]any{"verified_request_id": claims.RequestID},
	}
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	port := getenv("MOCK_RUNTIME_PORT", "7600")
	publicURL := getenv("MOCK_RUNTIME_PUBLIC_URL", "http://localhost:"+port)
	jwksURL := getenv("GATEWAY_JWKS_URL", "http://localhost:7100/v1/.well-known/jwks.json")
	issuer := getenv("GATEWAY_ISSUER", "")

	ctx := context.Background()
	keys, err := fetchJWKSWithRetry(ctx, jwksURL, 60*time.Second)
	if err != nil {
		// Fail closed — a runtime that can't verify call-tokens must not accept them.
		logger.Error("JWKS prime failed; cannot verify call-tokens", "url", jwksURL, "err", err)
		os.Exit(1)
	}

	srv := &mockServer{
		logger:   logger,
		keys:     keys,
		issuer:   issuer,
		audience: strings.TrimRight(publicURL, "/") + invokePath,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST "+invokePath, srv.handleInvoke)

	httpSrv := &http.Server{Addr: ":" + port, Handler: mux, ReadTimeout: 10 * time.Second, WriteTimeout: 10 * time.Second}
	logger.Info("mock-runtime listening", "port", port, "audience", srv.audience, "jwks", jwksURL)
	if err := httpSrv.ListenAndServe(); err != nil {
		logger.Error("mock-runtime failed", "err", err)
		os.Exit(1)
	}
}

// fetchJWKS primes the verifier's key set from the gateway's published JWKS.
func fetchJWKS(ctx context.Context, url string) (jwk.Set, error) {
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return jwk.Fetch(c, url)
}

// fetchJWKSWithRetry retries fetchJWKS every 500ms until deadline or success.
// Handles the startup race where mock-runtime launches before the gateway is ready.
func fetchJWKSWithRetry(ctx context.Context, url string, timeout time.Duration) (jwk.Set, error) {
	deadline := time.Now().Add(timeout)
	var lastErr error
	for time.Now().Before(deadline) {
		keys, err := fetchJWKS(ctx, url)
		if err == nil {
			return keys, nil
		}
		lastErr = err
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return nil, lastErr
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
