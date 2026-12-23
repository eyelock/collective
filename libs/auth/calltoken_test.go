package auth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwt"
)

func TestNewSignerFromPEM_RoundTrip(t *testing.T) {
	raw, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa key: %v", err)
	}
	pemBytes := pem.EncodeToMemory(&pem.Block{
		Type:  "RSA PRIVATE KEY",
		Bytes: x509.MarshalPKCS1PrivateKey(raw),
	})
	s, err := NewSignerFromPEM(testIssuer, pemBytes)
	if err != nil {
		t.Fatalf("NewSignerFromPEM: %v", err)
	}
	tok, err := s.Mint(sampleClaims(), testAudience, time.Minute)
	if err != nil {
		t.Fatalf("Mint with PEM-loaded key: %v", err)
	}
	if _, errMsg := VerifyCallToken(tok, s.PublicJWKS(), testIssuer, testAudience); errMsg != "" {
		t.Errorf("verify PEM-signed token: %s", errMsg)
	}
}

func TestNewSignerFromPEM_RejectsGarbage(t *testing.T) {
	if _, err := NewSignerFromPEM(testIssuer, []byte("-----BEGIN nonsense-----\nxxx\n-----END nonsense-----")); err == nil {
		t.Fatal("expected error loading a non-key PEM")
	}
}

func sampleClaims() CallTokenClaims {
	return CallTokenClaims{
		RequestID:       "req-1",
		CollectiveID:    "c0",
		CallerPartnerID: "00000000-0000-0000-0000-000000000001",
		CallerUsername:  "kai",
		AgentID:         "10000000-0000-0000-0000-000000000001",
		EngagementLevel: "assistant",
	}
}

const (
	testIssuer   = "http://collective0.local"
	testAudience = "https://partner-runtime.example/v1/invoke"
)

func TestCallToken_RoundTrip(t *testing.T) {
	s, err := GenerateSigner(testIssuer)
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	tok, err := s.Mint(sampleClaims(), testAudience, time.Minute)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	got, errMsg := VerifyCallToken(tok, s.PublicJWKS(), testIssuer, testAudience)
	if errMsg != "" {
		t.Fatalf("VerifyCallToken: %s", errMsg)
	}
	want := sampleClaims()
	if got != want {
		t.Errorf("claims round-trip mismatch:\n got %+v\nwant %+v", got, want)
	}
}

func TestCallToken_WrongAudienceRejected(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	tok, _ := s.Mint(sampleClaims(), testAudience, time.Minute)
	if _, errMsg := VerifyCallToken(tok, s.PublicJWKS(), testIssuer, "https://someone-else/v1/invoke"); errMsg == "" {
		t.Fatal("expected rejection for wrong audience")
	}
}

func TestCallToken_WrongIssuerRejected(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	tok, _ := s.Mint(sampleClaims(), testAudience, time.Minute)
	if _, errMsg := VerifyCallToken(tok, s.PublicJWKS(), "http://other-collective", testAudience); errMsg == "" {
		t.Fatal("expected rejection for wrong issuer")
	}
}

func TestCallToken_RogueKeyRejected(t *testing.T) {
	signer, _ := GenerateSigner(testIssuer)
	attacker, _ := GenerateSigner(testIssuer)
	tok, _ := signer.Mint(sampleClaims(), testAudience, time.Minute)
	// Verify the legit token against the attacker's JWKS → signature fails.
	if _, errMsg := VerifyCallToken(tok, attacker.PublicJWKS(), testIssuer, testAudience); errMsg == "" {
		t.Fatal("expected rejection: token not signed by the published key")
	}
}

func TestCallToken_GarbageRejected(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	if _, errMsg := VerifyCallToken("not.a.jwt", s.PublicJWKS(), testIssuer, testAudience); errMsg == "" {
		t.Fatal("expected rejection for garbage token")
	}
}

func TestCallToken_TTLClampedToMax(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	// Ask for 30m; ADR-0026 caps call-token lifetime at 5m.
	tok, err := s.Mint(sampleClaims(), testAudience, 30*time.Minute)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}
	parsed, err := jwt.Parse([]byte(tok), jwt.WithVerify(false), jwt.WithValidate(false))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if ttl := time.Until(mustExp(t, parsed)); ttl > callTokenMaxTTL+5*time.Second {
		t.Errorf("exp not clamped: %v out, want ≤ %v", ttl, callTokenMaxTTL)
	}
}

func TestCallToken_TTLDefaultsWhenZero(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	tok, _ := s.Mint(sampleClaims(), testAudience, 0)
	parsed, _ := jwt.Parse([]byte(tok), jwt.WithVerify(false), jwt.WithValidate(false))
	if ttl := time.Until(mustExp(t, parsed)); ttl <= 0 || ttl > callTokenDefaultTTL+5*time.Second {
		t.Errorf("ttl=0 should default to %v, got %v out", callTokenDefaultTTL, ttl)
	}
}

func TestCallToken_EmptyAudienceErrors(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	if _, err := s.Mint(sampleClaims(), "", time.Minute); err == nil {
		t.Fatal("expected error minting with empty audience")
	}
}

func TestCallToken_PublicJWKSHasOneKey(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	if n := s.PublicJWKS().Len(); n != 1 {
		t.Fatalf("PublicJWKS has %d keys, want 1", n)
	}
}

// mustExp returns the token's exp claim, failing the test when it is absent —
// a TTL assertion against a zero time would otherwise pass vacuously.
func mustExp(t *testing.T, tok jwt.Token) time.Time {
	t.Helper()
	exp, ok := tok.Expiration()
	if !ok {
		t.Fatal("token has no exp claim")
	}
	return exp
}
