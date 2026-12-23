package partyclient

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/libs/auth"
)

func TestClient_ImplementsChecker(t *testing.T) {
	var _ Checker = (*Client)(nil)
}

func TestIsParty_EmptyPartnerIDIsCleanFalse(t *testing.T) {
	// No HTTP round-trip should occur for an empty partnerID — asserted by
	// leaving BaseURL/HTTP unset; a real call would panic on a nil client.
	c := &Client{}
	ok, err := c.IsParty(context.Background(), "c-uuid", "review", "known", "")
	if err != nil {
		t.Fatalf("IsParty(empty partnerID): %v", err)
	}
	if ok {
		t.Error("IsParty(empty partnerID) = true, want false (silent-denial shape)")
	}
}

// TestPartyClient_MembershipAndSilentDenial exercises the full round-trip
// against a real call-token signer/verifier — moved here (rather than to
// internal/bindings, where it briefly sat alongside binding-authz tests
// purely by file proximity) with the ADR-0179 Tier 2 slice 9 bindings move:
// it tests partyclient's own Client, not bindings' logic.
func TestPartyClient_MembershipAndSilentDenial(t *testing.T) {
	const (
		vCaller       = "11111111-1111-1111-1111-111111111111"
		authzStranger = "66666666-6666-6666-6666-666666666666"
	)
	signer, err := auth.GenerateSigner("http://gateway.test")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	calls := 0
	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		// Verify EXACTLY as the registry does (party_internal.go): signature
		// against the collective JWKS, issuer, audience — and the verifier
		// REQUIRES collective_id + caller_partner_id (libs/auth). A fake that
		// only sniffed the Bearer prefix let a missing-claim bug reach CI.
		claims, errMsg := auth.VerifyCallToken(raw, signer.PublicJWKS(), "http://gateway.test", Audience)
		if errMsg != "" {
			t.Errorf("call-token failed registry-side verification: %s", errMsg)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if claims.CollectiveID != "c-uuid" {
			t.Errorf("collective_id = %q, want c-uuid", claims.CollectiveID)
		}
		switch {
		case strings.Contains(r.URL.Path, "/review/known/"):
			_, _ = w.Write([]byte(`{"parties":["` + vCaller + `"]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer reg.Close()

	pc := &Client{BaseURL: reg.URL, Signer: signer, HTTP: reg.Client()}

	ok, err := pc.IsParty(context.Background(), "c-uuid", "review", "known", vCaller)
	if err != nil || !ok {
		t.Fatalf("party = %v, %v; want true, nil", ok, err)
	}
	ok, err = pc.IsParty(context.Background(), "c-uuid", "review", "known", authzStranger)
	if err != nil || ok {
		t.Fatalf("non-party = %v, %v; want false, nil", ok, err)
	}
	// Absent context (404) is a clean deny, not an error.
	ok, err = pc.IsParty(context.Background(), "c-uuid", "review", "absent", vCaller)
	if err != nil || ok {
		t.Fatalf("absent = %v, %v; want false, nil", ok, err)
	}
	// Empty caller short-circuits without an HTTP call.
	before := calls
	if ok, err := pc.IsParty(context.Background(), "c-uuid", "review", "known", ""); err != nil || ok {
		t.Fatalf("empty caller = %v, %v; want false, nil", ok, err)
	}
	if calls != before {
		t.Error("empty caller must not hit the registry")
	}
}
