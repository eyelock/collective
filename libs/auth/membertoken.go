package auth

// Member session tokens (ADR-0045): the standing login credential for an
// invited member (Contractor/Associate) who has no Keycloak account. They are
// the THIRD token class in this package, all sharing the collective's signing
// key + published JWKS (ADR-0032):
//
//   - Keycloak partner JWT  — iss=Keycloak,   sub=partner_id,  session TTL  (full Partners)
//   - call-token            — iss=collective,  sub=request_id,  ≤5m          (one service hop)
//   - member session token  — iss=collective,  sub=partner_id,  hours        (invited member)
//
// A member token is minted by the gateway (sole key holder) when an invitation
// is accepted, and on the web magic-link path. It is verified against the same
// collective JWKS the services already trust — distinguished from a call-token
// by the `token_use:"member_session"` claim, so the two can never be confused.

import (
	"errors"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

const (
	memberTokenUse        = "member_session"
	memberTokenDefaultTTL = 12 * time.Hour
	memberTokenMaxTTL     = 7 * 24 * time.Hour
)

// MemberTokenClaims is the verified identity a member session token asserts.
// PartnerID maps to the JWT `sub`; the rest are private claims. Shaped to drop
// straight into the same caller identity a partner JWT yields (see auth.Claims).
type MemberTokenClaims struct {
	PartnerID      string
	CollectiveID   string
	CollectiveSlug string
	Username       string
	Tier           string // "contractor" | "associate" — informational, never an authz input
}

// MintMemberToken signs a member session token for the invited member with ttl
// (clamped to [default, max]). The collective is both issuer and audience for
// its own members' sessions. Minted only by the Signer's holder (the gateway).
func (s *Signer) MintMemberToken(c MemberTokenClaims, ttl time.Duration) (string, error) {
	if c.PartnerID == "" {
		return "", errors.New("member token missing partner id")
	}
	if c.CollectiveID == "" {
		return "", errors.New("member token missing collective id")
	}
	if ttl <= 0 {
		ttl = memberTokenDefaultTTL
	}
	if ttl > memberTokenMaxTTL {
		ttl = memberTokenMaxTTL
	}
	now := time.Now()
	tok, err := jwt.NewBuilder().
		Issuer(s.issuer).
		Audience([]string{s.issuer}).
		Subject(c.PartnerID).
		IssuedAt(now).
		Expiration(now.Add(ttl)).
		Claim("token_use", memberTokenUse).
		Claim("collective_id", c.CollectiveID).
		Claim("collective_slug", c.CollectiveSlug).
		Claim("preferred_username", c.Username).
		Claim("tier", c.Tier).
		Build()
	if err != nil {
		return "", err
	}
	signed, err := jwt.Sign(tok, jwt.WithKey(jwa.RS256(), s.priv))
	if err != nil {
		return "", err
	}
	return string(signed), nil
}

// VerifyMemberToken validates a collective-signed member session token against
// the publishing collective's JWKS (+ issuer, + audience=issuer, + exp) and
// asserts token_use, so a call-token can never be presented as a standing
// session and vice versa. errMsg is "" on success. Pure — testable with a
// generated Signer.
func VerifyMemberToken(rawToken string, keys jwk.Set, issuer string) (MemberTokenClaims, string) {
	opts := []jwt.ParseOption{jwt.WithKeySet(keys), jwt.WithValidate(true)}
	if issuer != "" {
		opts = append(opts, jwt.WithIssuer(issuer), jwt.WithAudience(issuer))
	}
	tok, err := jwt.Parse([]byte(rawToken), opts...)
	if err != nil {
		return MemberTokenClaims{}, "invalid member token: " + err.Error()
	}
	if stringClaim(tok, "token_use") != memberTokenUse {
		return MemberTokenClaims{}, "not a member session token"
	}
	sub, _ := tok.Subject()
	c := MemberTokenClaims{
		PartnerID:      sub,
		CollectiveID:   stringClaim(tok, "collective_id"),
		CollectiveSlug: stringClaim(tok, "collective_slug"),
		Username:       stringClaim(tok, "preferred_username"),
		Tier:           stringClaim(tok, "tier"),
	}
	if c.PartnerID == "" || c.CollectiveID == "" {
		return MemberTokenClaims{}, "member token missing sub or collective_id"
	}
	return c, ""
}
