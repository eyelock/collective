package main

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/auth"
)

const (
	testIssuer = "http://gateway.local"
	testAud    = "http://localhost:7600/v1/invoke"
)

func testServer(t *testing.T) (*mockServer, *auth.Signer) {
	t.Helper()
	signer, err := auth.GenerateSigner(testIssuer)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	return &mockServer{
		logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		keys:     signer.PublicJWKS(),
		issuer:   testIssuer,
		audience: testAud,
	}, signer
}

func mint(t *testing.T, signer *auth.Signer, aud string) string {
	t.Helper()
	tok, err := signer.Mint(auth.CallTokenClaims{
		RequestID:       "req-9",
		CollectiveID:    "0c000000-0000-0000-0000-000000000000",
		CallerPartnerID: "00000000-0000-0000-0000-000000000001",
		AgentID:         "agent-1",
		EngagementLevel: "assistant",
	}, aud, time.Minute)
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	return tok
}

func invoke(s *mockServer, bearer string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(invokeRequest{AgentID: "agent-1", AgentName: "poet", EngagementLevel: "assistant"})
	r := httptest.NewRequest(http.MethodPost, invokePath, bytes.NewReader(body))
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	s.handleInvoke(rec, r)
	return rec
}

// The contract proof from the runtime's side: a valid call-token verifies and a
// canned response WITH safeguards comes back.
func TestHandleInvoke_VerifiesAndResponds(t *testing.T) {
	s, signer := testServer(t)
	rec := invoke(s, mint(t, signer, testAud))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, body=%s", rec.Code, rec.Body.String())
	}
	var resp invokeResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Status != "ok" {
		t.Errorf("status = %q", resp.Status)
	}
	// FR35/36/37 — safeguards must be present, else the gateway downgrades to error.
	if len(resp.Safeguards) == 0 {
		t.Errorf("safeguards missing: %+v", resp)
	}
	if resp.Usage.Model == "" {
		t.Errorf("usage not populated: %+v", resp.Usage)
	}
}

func TestHandleInvoke_RejectsBadToken(t *testing.T) {
	s, _ := testServer(t)
	t.Run("no token", func(t *testing.T) {
		if rec := invoke(s, ""); rec.Code != http.StatusUnauthorized {
			t.Errorf("code = %d", rec.Code)
		}
	})
	t.Run("garbage token", func(t *testing.T) {
		if rec := invoke(s, "not.a.jwt"); rec.Code != http.StatusUnauthorized {
			t.Errorf("code = %d", rec.Code)
		}
	})
}

// A token minted for a different audience must be rejected — the runtime only
// honours tokens scoped to its own /v1/invoke endpoint.
func TestHandleInvoke_RejectsWrongAudience(t *testing.T) {
	s, signer := testServer(t)
	if rec := invoke(s, mint(t, signer, "http://someone-else/v1/invoke")); rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401", rec.Code)
	}
}

// A token signed by a different collective (key the runtime doesn't trust) fails.
func TestHandleInvoke_RejectsUntrustedSigner(t *testing.T) {
	s, _ := testServer(t)
	other, _ := auth.GenerateSigner(testIssuer)
	if rec := invoke(s, mint(t, other, testAud)); rec.Code != http.StatusUnauthorized {
		t.Errorf("code = %d, want 401", rec.Code)
	}
}

func TestCannedResponse_CarriesClaims(t *testing.T) {
	resp := cannedResponse(invokeRequest{AgentName: "poet"}, auth.CallTokenClaims{CallerPartnerID: "p1", RequestID: "r1"})
	if resp.Extensions["verified_request_id"] != "r1" {
		t.Errorf("request id not echoed: %v", resp.Extensions)
	}
	if resp.Safeguards["source_attribution"].(map[string]any)["agent"] != "poet" {
		t.Errorf("agent not attributed: %v", resp.Safeguards)
	}
}
