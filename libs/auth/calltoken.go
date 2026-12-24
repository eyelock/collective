package auth

// Call-tokens (ADR-0026): short-lived, collective-signed JWTs that assert a
// caller identity for a single service-to-service or outbound call — distinct
// from the Keycloak-issued *partner* JWTs verified elsewhere in this package.
//
//   - The collective is the issuer; it signs with its own RSA key (NOT
//     Keycloak's). Verifiers check the signature against the collective's
//     published JWKS (see Signer.PublicJWKS / the gateway's well-known endpoint).
//   - Short TTL (60s default, capped at 5m per ADR-0026) — a leaked token is
//     usable for seconds against one audience, not as a standing credential.
//   - Custody: the gateway is the sole holder of the private key + sole minter
//     (ADR-0032). Other services only ever *verify*.

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"fmt"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwa"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

const (
	callTokenDefaultTTL = 60 * time.Second
	callTokenMaxTTL     = 5 * time.Minute
)

// CallTokenClaims is the verified identity + context a call-token asserts.
// RequestID maps to the JWT `sub`; the rest are private claims.
type CallTokenClaims struct {
	RequestID       string
	CollectiveID    string
	CollectiveSlug  string
	CallerPartnerID string
	CallerUsername  string
	AgentID         string
	EngagementLevel string
}

// Signer mints + signs call-tokens with the collective's private key and
// publishes the matching public key as a JWKS for verifiers.
type Signer struct {
	issuer   string  // calling collective URL → the call-token `iss`
	priv     jwk.Key // RSA private key (carries kid + alg)
	pubSet   jwk.Set // cached single-key public JWKS
	replyKey []byte  // MAC key for email reply tokens (replytoken.go)
}

// GenerateSigner mints a fresh RSA-2048 signing key — for dev / tests where no
// persistent collective key is provisioned. Production should load a stable key
// via NewSignerFromPEM so the published JWKS survives restarts.
func GenerateSigner(issuer string) (*Signer, error) {
	raw, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return nil, err
	}
	return newSigner(issuer, raw)
}

// NewSignerFromPEM loads a PKCS#1/PKCS#8 RSA private key from PEM bytes.
func NewSignerFromPEM(issuer string, pemBytes []byte) (*Signer, error) {
	raw, err := jwk.ParseKey(pemBytes, jwk.WithPEM(true))
	if err != nil {
		return nil, fmt.Errorf("parse signing key PEM: %w", err)
	}
	var rsaKey rsa.PrivateKey
	if err := jwk.Export(raw, &rsaKey); err != nil {
		return nil, fmt.Errorf("signing key is not RSA: %w", err)
	}
	return newSigner(issuer, &rsaKey)
}

func newSigner(issuer string, raw *rsa.PrivateKey) (*Signer, error) {
	if issuer == "" {
		return nil, errors.New("call-token issuer is empty")
	}
	priv, err := jwk.Import(raw)
	if err != nil {
		return nil, err
	}
	// A stable kid lets verifiers cache + match keys across rotation.
	kid, err := keyThumbprint(priv)
	if err != nil {
		return nil, err
	}
	_ = priv.Set(jwk.KeyIDKey, kid)
	_ = priv.Set(jwk.AlgorithmKey, jwa.RS256())

	pub, err := priv.PublicKey()
	if err != nil {
		return nil, err
	}
	pubSet := jwk.NewSet()
	if err := pubSet.AddKey(pub); err != nil {
		return nil, err
	}
	return &Signer{issuer: issuer, priv: priv, pubSet: pubSet, replyKey: replyTokenKey(raw)}, nil
}

func keyThumbprint(k jwk.Key) (string, error) {
	tp, err := k.Thumbprint(crypto.SHA256)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", tp), nil
}

// Mint signs a call-token for the given audience with ttl (clamped to
// [default, max] per ADR-0026).
func (s *Signer) Mint(c CallTokenClaims, audience string, ttl time.Duration) (string, error) {
	if audience == "" {
		return "", errors.New("call-token audience is empty")
	}
	if ttl <= 0 {
		ttl = callTokenDefaultTTL
	}
	if ttl > callTokenMaxTTL {
		ttl = callTokenMaxTTL
	}
	now := time.Now()
	tok, err := jwt.NewBuilder().
		Issuer(s.issuer).
		Audience([]string{audience}).
		Subject(c.RequestID).
		IssuedAt(now).
		Expiration(now.Add(ttl)).
		Claim("collective_id", c.CollectiveID).
		Claim("collective_slug", c.CollectiveSlug).
		Claim("caller_partner_id", c.CallerPartnerID).
		Claim("caller_username", c.CallerUsername).
		Claim("agent_id", c.AgentID).
		Claim("engagement_level", c.EngagementLevel).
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

// PublicJWKS returns the public key set to publish at the collective's
// /v1/.well-known/jwks.json so verifiers can check call-token signatures.
func (s *Signer) PublicJWKS() jwk.Set { return s.pubSet }

// Issuer returns the call-token `iss` (the calling collective URL) so a verifier
// co-located with the signer (e.g. the gateway's own internal-dispatch hop) can
// assert it against its own JWKS.
func (s *Signer) Issuer() string { return s.issuer }

// VerifyCallToken validates a collective-signed call-token against the
// publishing collective's JWKS (+ issuer, + audience, + exp). errMsg is ""
// on success. Pure — testable with a generated Signer.
func VerifyCallToken(rawToken string, keys jwk.Set, issuer, audience string) (CallTokenClaims, string) {
	opts := []jwt.ParseOption{jwt.WithKeySet(keys), jwt.WithValidate(true)}
	if issuer != "" {
		opts = append(opts, jwt.WithIssuer(issuer))
	}
	if audience != "" {
		opts = append(opts, jwt.WithAudience(audience))
	}
	tok, err := jwt.Parse([]byte(rawToken), opts...)
	if err != nil {
		return CallTokenClaims{}, "invalid call-token: " + err.Error()
	}
	sub, _ := tok.Subject()
	c := CallTokenClaims{RequestID: sub}
	// Member session tokens carry token_use="member_session" (ADR-0045). Reject
	// them here so a member token can never be presented as a call-token.
	if stringClaim(tok, "token_use") == memberTokenUse {
		return CallTokenClaims{}, "not a call-token"
	}
	c.CollectiveID = stringClaim(tok, "collective_id")
	c.CollectiveSlug = stringClaim(tok, "collective_slug")
	c.CallerPartnerID = stringClaim(tok, "caller_partner_id")
	c.CallerUsername = stringClaim(tok, "caller_username")
	c.AgentID = stringClaim(tok, "agent_id")
	c.EngagementLevel = stringClaim(tok, "engagement_level")
	if c.CollectiveID == "" {
		return CallTokenClaims{}, "call-token missing collective_id"
	}
	return c, ""
}
