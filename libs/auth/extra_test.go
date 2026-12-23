package auth

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
)

// TestIssuer_ReturnsConstructionValue pins the zero-covered Issuer() method.
func TestIssuer_ReturnsConstructionValue(t *testing.T) {
	s, err := GenerateSigner("http://my-collective.example.com")
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	if got := s.Issuer(); got != "http://my-collective.example.com" {
		t.Errorf("Issuer() = %q, want http://my-collective.example.com", got)
	}
}

// TestNewSigner_EmptyIssuerErrors covers the `if issuer == ""` guard in newSigner.
func TestNewSigner_EmptyIssuerErrors(t *testing.T) {
	_, err := GenerateSigner("")
	if err == nil || !strings.Contains(err.Error(), "issuer is empty") {
		t.Errorf("expected issuer-empty error, got: %v", err)
	}
}

// TestNew_EmptyIssuerErrors covers the `if issuer == ""` fast-fail in New().
// No network is needed — the guard fires before any JWKS fetch.
func TestNew_EmptyIssuerErrors(t *testing.T) {
	_, err := New(context.Background(), "", "audience")
	if err == nil || !strings.Contains(err.Error(), "OIDC issuer is empty") {
		t.Errorf("New(empty issuer) = %v, want OIDC issuer is empty", err)
	}
}

// TestNewSignerFromPEM_RejectsECKey exercises the `jwk.Export(raw, &rsaKey)` error path
// in NewSignerFromPEM: the PEM is valid but the key is ECDSA, not RSA.
func TestNewSignerFromPEM_RejectsECKey(t *testing.T) {
	ecKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate EC key: %v", err)
	}
	der, err := x509.MarshalECPrivateKey(ecKey)
	if err != nil {
		t.Fatalf("marshal EC key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})
	_, err = NewSignerFromPEM(testIssuer, pemBytes)
	if err == nil || !strings.Contains(err.Error(), "signing key is not RSA") {
		t.Errorf("NewSignerFromPEM(EC key) = %v, want signing-key-is-not-RSA error", err)
	}
}
