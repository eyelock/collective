package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/auth"
)

const gwIssuer = "http://gateway.local"

func sampleInvokeReq() invokeRequest {
	return invokeRequest{
		RequestID:       "req-1",
		AgentID:         "10000000-0000-0000-0000-000000000009",
		AgentName:       "tell-me-a-poem",
		EngagementLevel: "assistant",
		Caller: invokeCaller{
			PartnerID:      "00000000-0000-0000-0000-000000000001",
			Username:       "kai",
			CollectiveID:   "0c000000-0000-0000-0000-000000000000",
			CollectiveSlug: "c0",
		},
		Payload: map[string]any{"query": "a poem about CI"},
	}
}

// TestPartnerRuntimeInvoke_RoundTrip is the contract proof: the gateway mints a
// call-token, the mock runtime VERIFIES it against the gateway's JWKS (NFR9
// mutual trust), and the response round-trips.
func TestPartnerRuntimeInvoke_RoundTrip(t *testing.T) {
	signer, err := auth.GenerateSigner(gwIssuer)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	var gotClaims auth.CallTokenClaims
	var runtimeURL string

	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/invoke" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		raw, errMsg := auth.ExtractBearer(r.Header.Get("Authorization"))
		if errMsg != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		// The runtime trusts the collective's published key, and checks aud is
		// THIS runtime's endpoint — the heart of the mutual-trust contract.
		claims, vErr := auth.VerifyCallToken(raw, signer.PublicJWKS(), gwIssuer, runtimeURL+"/v1/invoke")
		if vErr != "" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(vErr))
			return
		}
		gotClaims = claims
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","result":{"answer":"roses are red"},` +
			`"usage":{"model":"claude","cost_usd":0.002},` +
			`"safeguards":{"ai_declaration":"You are interacting with an AI agent"}}`))
	}))
	defer ts.Close()
	runtimeURL = ts.URL

	c := newPartnerRuntimeClient(signer, 5*time.Second)
	resp, status, err := c.Invoke(context.Background(), ts.URL, sampleInvokeReq(), time.Minute)
	if err != nil || status != "ok" {
		t.Fatalf("Invoke = (%q, %v), want ok", status, err)
	}
	if resp.Result["answer"] != "roses are red" {
		t.Errorf("result = %v", resp.Result)
	}
	// The runtime received the verified caller identity from the token.
	if gotClaims.CallerPartnerID != "00000000-0000-0000-0000-000000000001" ||
		gotClaims.CollectiveSlug != "c0" || gotClaims.AgentID != sampleInvokeReq().AgentID {
		t.Errorf("call-token claims not propagated: %+v", gotClaims)
	}
}

func TestPartnerRuntimeInvoke_StatusMapping(t *testing.T) {
	signer, _ := auth.GenerateSigner(gwIssuer)
	cases := []struct {
		name       string
		httpStatus int
		body       string
		wantStatus string
	}{
		{"payment required → denied:partner_payment", http.StatusPaymentRequired, "", "denied:partner_payment"},
		{"forbidden → denied:partner_auth", http.StatusForbidden, "", "denied:partner_auth"},
		{"unauthorized → denied:partner_auth", http.StatusUnauthorized, "", "denied:partner_auth"},
		{"too many requests → rate_limited", http.StatusTooManyRequests, "", "rate_limited"},
		{"server error → error", http.StatusInternalServerError, "boom", "error"},
		{"200 without safeguards → error", http.StatusOK, `{"status":"ok","result":{}}`, "error"},
		{"200 with safeguards → runtime status", http.StatusOK, `{"status":"ok","result":{},"safeguards":{"x":"y"}}`, "ok"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(tc.httpStatus)
				_, _ = w.Write([]byte(tc.body))
			}))
			defer ts.Close()
			c := newPartnerRuntimeClient(signer, 5*time.Second)
			_, status, _ := c.Invoke(context.Background(), ts.URL, sampleInvokeReq(), time.Minute)
			if status != tc.wantStatus {
				t.Errorf("status = %q, want %q", status, tc.wantStatus)
			}
		})
	}
}

func TestPartnerRuntimeInvoke_TransportErrorIsTimeout(t *testing.T) {
	signer, _ := auth.GenerateSigner(gwIssuer)
	c := newPartnerRuntimeClient(signer, time.Second)
	// Nothing listening → transport error → "timeout" status.
	_, status, err := c.Invoke(context.Background(), "http://127.0.0.1:0", sampleInvokeReq(), time.Minute)
	if status != "timeout" || err == nil {
		t.Fatalf("got (%q, %v), want timeout + error", status, err)
	}
}
