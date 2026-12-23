package auth

import (
	"testing"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwt"
)

func sampleMemberClaims() MemberTokenClaims {
	return MemberTokenClaims{
		PartnerID:      "00000000-0000-0000-0000-0000000000a1",
		CollectiveID:   "0c000000-0000-0000-0000-000000000000",
		CollectiveSlug: "c0",
		Username:       "dana-contractor",
		Tier:           "associate",
	}
}

func TestMemberToken_RoundTrip(t *testing.T) {
	s, err := GenerateSigner(testIssuer)
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	tok, err := s.MintMemberToken(sampleMemberClaims(), time.Hour)
	if err != nil {
		t.Fatalf("MintMemberToken: %v", err)
	}
	got, errMsg := VerifyMemberToken(tok, s.PublicJWKS(), testIssuer)
	if errMsg != "" {
		t.Fatalf("VerifyMemberToken: %s", errMsg)
	}
	if got != sampleMemberClaims() {
		t.Errorf("claims round-trip mismatch:\n got %+v\nwant %+v", got, sampleMemberClaims())
	}
}

func TestMemberToken_WrongIssuerRejected(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	tok, _ := s.MintMemberToken(sampleMemberClaims(), time.Hour)
	if _, errMsg := VerifyMemberToken(tok, s.PublicJWKS(), "http://other-collective"); errMsg == "" {
		t.Fatal("expected rejection for wrong issuer")
	}
}

func TestMemberToken_RogueKeyRejected(t *testing.T) {
	signer, _ := GenerateSigner(testIssuer)
	attacker, _ := GenerateSigner(testIssuer)
	tok, _ := signer.MintMemberToken(sampleMemberClaims(), time.Hour)
	if _, errMsg := VerifyMemberToken(tok, attacker.PublicJWKS(), testIssuer); errMsg == "" {
		t.Fatal("expected rejection: token not signed by the published key")
	}
}

func TestMemberToken_GarbageRejected(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	if _, errMsg := VerifyMemberToken("not.a.jwt", s.PublicJWKS(), testIssuer); errMsg == "" {
		t.Fatal("expected rejection for garbage token")
	}
}

// The two collective-signed token classes must never be interchangeable
// (ADR-0045): a call-token is not a standing session, and a member token is not
// a single-hop call credential.
func TestMemberToken_CallTokenNotAcceptedAsMember(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	callTok, _ := s.Mint(sampleClaims(), testAudience, time.Minute)
	if _, errMsg := VerifyMemberToken(callTok, s.PublicJWKS(), testIssuer); errMsg == "" {
		t.Fatal("expected a call-token to be rejected by VerifyMemberToken (no token_use)")
	}
}

func TestMemberToken_MemberTokenNotAcceptedAsCall(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	memberTok, _ := s.MintMemberToken(sampleMemberClaims(), time.Hour)
	// Even if an attacker matches the audience to the issuer, a member token
	// carries token_use="member_session" → VerifyCallToken fails closed on that discriminator.
	if _, errMsg := VerifyCallToken(memberTok, s.PublicJWKS(), testIssuer, testIssuer); errMsg == "" {
		t.Fatal("expected a member token to be rejected by VerifyCallToken")
	}
}

func TestMemberToken_TTLClampedToMax(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	tok, err := s.MintMemberToken(sampleMemberClaims(), 90*24*time.Hour) // ask for 90d
	if err != nil {
		t.Fatalf("MintMemberToken: %v", err)
	}
	parsed, _ := jwt.Parse([]byte(tok), jwt.WithVerify(false), jwt.WithValidate(false))
	if ttl := time.Until(mustExp(t, parsed)); ttl > memberTokenMaxTTL+5*time.Second {
		t.Errorf("exp not clamped: %v out, want ≤ %v", ttl, memberTokenMaxTTL)
	}
}

func TestMemberToken_TTLDefaultsWhenZero(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	tok, _ := s.MintMemberToken(sampleMemberClaims(), 0)
	parsed, _ := jwt.Parse([]byte(tok), jwt.WithVerify(false), jwt.WithValidate(false))
	if ttl := time.Until(mustExp(t, parsed)); ttl <= 0 || ttl > memberTokenDefaultTTL+5*time.Second {
		t.Errorf("ttl=0 should default to %v, got %v out", memberTokenDefaultTTL, ttl)
	}
}

func TestMemberToken_RequiresPartnerAndCollective(t *testing.T) {
	s, _ := GenerateSigner(testIssuer)
	if _, err := s.MintMemberToken(MemberTokenClaims{CollectiveID: "c0"}, time.Hour); err == nil {
		t.Error("expected error minting without partner id")
	}
	if _, err := s.MintMemberToken(MemberTokenClaims{PartnerID: "p1"}, time.Hour); err == nil {
		t.Error("expected error minting without collective id")
	}
}
