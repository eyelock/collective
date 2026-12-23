package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/eyelock/collective/libs/auth"
)

// Exercises the registry's first call-token verification path end to end (ADR-0084):
// a collective signer publishes its JWKS at the well-known endpoint, the
// Authenticator primes its cache from that issuer (the member-token cache, reused
// for call-tokens), and VerifyCallToken accepts a correctly-audienced token and
// rejects everything else — the guard behind the internal parties read.

// callTokenFixture stands up a JWKS server keyed to a signer whose issuer is the
// server URL (EnableMemberTokens appends the well-known path to it), and a primed
// Authenticator. The signer signs with the server URL as issuer so verify matches.
func callTokenFixture(t *testing.T) (*Authenticator, *auth.Signer) {
	t.Helper()
	var holder atomic.Value // *auth.Signer
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/.well-known/jwks.json" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(holder.Load().(*auth.Signer).PublicJWKS())
	}))
	t.Cleanup(srv.Close)

	signer, err := auth.GenerateSigner(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	holder.Store(signer)

	a := &Authenticator{logger: discardLogger()}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := a.EnableMemberTokens(ctx, srv.URL, ""); err != nil {
		t.Fatalf("EnableMemberTokens: %v", err)
	}
	return a, signer
}

func TestVerifyCallToken_AcceptsCorrectAudience(t *testing.T) {
	a, signer := callTokenFixture(t)
	tok, err := signer.Mint(auth.CallTokenClaims{
		RequestID: "r1", CollectiveID: "c-uuid", CallerPartnerID: "p-1",
	}, internalPartiesAudience, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	claims, ok := a.VerifyCallToken(httptest.NewRequest(http.MethodGet, "/x", nil), tok, internalPartiesAudience)
	if !ok {
		t.Fatal("valid call-token rejected")
	}
	if claims.CollectiveID != "c-uuid" || claims.CallerPartnerID != "p-1" {
		t.Fatalf("claims = %+v, want collective c-uuid / caller p-1", claims)
	}
}

func TestVerifyCallToken_RejectsWrongAudienceAndGarbage(t *testing.T) {
	a, signer := callTokenFixture(t)
	tok, err := signer.Mint(auth.CallTokenClaims{RequestID: "r1", CollectiveID: "c", CallerPartnerID: "p"},
		"collective:internal/other", time.Minute) // wrong audience
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := a.VerifyCallToken(httptest.NewRequest(http.MethodGet, "/x", nil), tok, internalPartiesAudience); ok {
		t.Fatal("wrong-audience token accepted")
	}
	if _, ok := a.VerifyCallToken(httptest.NewRequest(http.MethodGet, "/x", nil), "garbage", internalPartiesAudience); ok {
		t.Fatal("garbage token accepted")
	}
}

func TestVerifyCallToken_NilCacheFailsClosed(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	if _, ok := a.VerifyCallToken(httptest.NewRequest(http.MethodGet, "/x", nil), "tok", internalPartiesAudience); ok {
		t.Fatal("nil cache should fail closed")
	}
}
