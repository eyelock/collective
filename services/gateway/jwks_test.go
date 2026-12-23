package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/lestrrat-go/jwx/v3/jwk"

	"github.com/eyelock/collective/libs/auth"
)

func TestHandleJWKS(t *testing.T) {
	signer, err := auth.GenerateSigner("http://gateway.local")
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	s := &server{logger: discardLogger(), signer: signer}

	rec := httptest.NewRecorder()
	s.handleJWKS(rec, httptest.NewRequest(http.MethodGet, "/v1/.well-known/jwks.json", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("content-type = %q", ct)
	}
	// The published body must parse as a JWKS with exactly the one public key.
	set, err := jwk.Parse(rec.Body.Bytes())
	if err != nil {
		t.Fatalf("published JWKS does not parse: %v", err)
	}
	if set.Len() != 1 {
		t.Errorf("JWKS has %d keys, want 1", set.Len())
	}
	// And it must be public-only — no private material leaked.
	k, _ := set.Key(0)
	if k.Has("d") {
		t.Error("published JWKS leaked the RSA private exponent 'd'")
	}
	if _, ok := k.(jwk.RSAPrivateKey); ok {
		t.Error("published JWKS key parsed as an RSA private key")
	}
}

// TestHandleCollectiveConfiguration verifies the gateway advertises the issuer
// it actually mints, so the registry's boot cross-check sees the truth (#218).
func TestHandleCollectiveConfiguration(t *testing.T) {
	signer, err := auth.GenerateSigner("https://c0.example.test")
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	s := &server{logger: discardLogger(), signer: signer}

	rec := httptest.NewRecorder()
	s.handleCollectiveConfiguration(rec, httptest.NewRequest(http.MethodGet, "/v1/.well-known/collective-configuration", nil))

	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
	var cfg struct {
		Issuer  string `json:"issuer"`
		JWKSURI string `json:"jwks_uri"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("body does not parse: %v", err)
	}
	if cfg.Issuer != "https://c0.example.test" {
		t.Errorf("issuer = %q, want the signer's issuer", cfg.Issuer)
	}
	if cfg.JWKSURI != "https://c0.example.test/v1/.well-known/jwks.json" {
		t.Errorf("jwks_uri = %q", cfg.JWKSURI)
	}
}
