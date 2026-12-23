// Package auth is the single verified-JWT path for the platform (ADR-0031),
// extracted from the gateway so web, registry, and meter validate partner
// tokens the same way (ADR-0029 — no per-service copy of this logic).
//
// Validation is local: a token's signature is checked against Keycloak's
// cached JWKS public keys, with no per-request round-trip to the IdP. The
// package carries no business logic, no domain types, and no database access.
//
// Multi-realm support (ADR-0104): NewMulti accepts a set of trusted issuer
// URLs, dispatches JWKS lookup by the token's iss claim, and rejects unknown
// realms before any cryptographic work.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/lestrrat-go/httprc/v3"
	"github.com/lestrrat-go/jwx/v3/jwk"
	"github.com/lestrrat-go/jwx/v3/jwt"
)

// Claims is the verified identity extracted from a partner JWT. PartnerID and
// CollectiveID are required (verification fails closed without them); Username
// (preferred_username) is best-effort and may be empty.
type Claims struct {
	PartnerID    string
	CollectiveID string // collective_id claim — a slug in Phase 1
	Username     string // preferred_username
}

// Authenticator validates partner JWTs against Keycloak's JWKS. The key set is
// cached and refreshed in the background, so VerifyToken does no network I/O on
// the hot path once primed.
//
// Multi-realm mode: issuers maps each trusted issuer URL to its JWKS URL.
// VerifyToken reads the token's iss claim, rejects unknown issuers before any
// crypto, then verifies the token against that issuer's keyset only.
type Authenticator struct {
	issuers  map[string]string  // issuer URL → JWKS URL; the trust allowlist
	keysets  map[string]jwk.Set // issuer URL → in-memory keyset (test seam; nil in production)
	audience string
	cache    *jwk.Cache // nil when keysets is set
}

// jwksURLForIssuer derives the JWKS endpoint for an issuer URL.
// If OIDC_JWKS_BASE_URL is set, the scheme+host of the issuer URL is replaced
// with that value so JWKS is fetched over the internal network (e.g.
// http://keycloak:8080) while the iss claim is still validated against the
// public issuer URL. Unset in dev — dev services reach Keycloak directly.
func jwksURLForIssuer(issuer string) string {
	base := os.Getenv("OIDC_JWKS_BASE_URL")
	if base != "" {
		if u, err := url.Parse(issuer); err == nil {
			return strings.TrimRight(base, "/") + u.Path + "/protocol/openid-connect/certs"
		}
	}
	return strings.TrimRight(issuer, "/") + "/protocol/openid-connect/certs"
}

// NewMulti primes a JWKS cache for each issuer in the trusted set. It fails
// closed if any issuer's JWKS endpoint is unreachable at startup. Issuer URLs
// must be byte-exact matches for the token's iss claim.
func NewMulti(ctx context.Context, issuers []string, audience string) (*Authenticator, error) {
	if len(issuers) == 0 {
		return nil, errors.New("at least one OIDC issuer is required")
	}
	issuerMap := make(map[string]string, len(issuers))
	for _, iss := range issuers {
		if iss == "" {
			return nil, errors.New("OIDC issuer list contains an empty entry")
		}
		issuerMap[iss] = jwksURLForIssuer(iss)
	}

	cache, err := NewJWKSCache(ctx)
	if err != nil {
		return nil, err
	}
	for _, jwksURL := range issuerMap {
		if err := RegisterJWKS(ctx, cache, jwksURL); err != nil {
			return nil, err
		}
		// Retry with backoff: on first boot the JWKS endpoint may be unreachable
		// until Caddy obtains its ACME certificate. Fail after 2 minutes.
		primeCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		err := primeWithBackoff(primeCtx, cache, jwksURL)
		cancel()
		if err != nil {
			return nil, err
		}
	}
	return &Authenticator{issuers: issuerMap, audience: audience, cache: cache}, nil
}

// New primes a JWKS cache from the issuer's well-known certs endpoint. It
// retries with exponential backoff for up to 2 minutes — on first boot the
// JWKS endpoint may not be reachable until the TLS proxy obtains its ACME
// certificate. Fails closed on timeout. Single-issuer convenience wrapper;
// prefer NewMulti for new callers.
func New(ctx context.Context, issuer, audience string) (*Authenticator, error) {
	if issuer == "" {
		return nil, errors.New("OIDC issuer is empty")
	}
	return NewMulti(ctx, []string{issuer}, audience)
}

// newWithKeysets is a test seam that bypasses JWKS fetching. The keysets map
// mirrors the production issuers allowlist: each trusted issuer URL maps to its
// public JWK set held in memory.
func newWithKeysets(keysets map[string]jwk.Set, audience string) *Authenticator {
	return &Authenticator{keysets: keysets, audience: audience}
}

// getKeys returns the public key set for the given issuer. Unknown issuers are
// rejected here — before any signature work — making the issuers map the sole
// trust gate (ADR-0104).
func (a *Authenticator) getKeys(ctx context.Context, iss string) (jwk.Set, error) {
	if a.keysets != nil {
		ks, ok := a.keysets[iss]
		if !ok {
			return nil, errors.New("untrusted issuer")
		}
		return ks, nil
	}
	jwksURL, ok := a.issuers[iss]
	if !ok {
		return nil, errors.New("untrusted issuer")
	}
	return LookupJWKS(ctx, a.cache, jwksURL)
}

// jwksLookupTimeout bounds a cache read. A read is served by the cache's
// background goroutine, so if that goroutine were ever gone a read would
// otherwise block until the request context ends; this makes it fail closed.
const jwksLookupTimeout = 5 * time.Second

// NewJWKSCache starts a JWKS cache whose background fetcher lives for the
// process. jwx v3's cache stops serving reads once the context it was started
// with is cancelled (reads then block), so it must not inherit a startup or
// request deadline from ctx — only its values.
func NewJWKSCache(ctx context.Context) (*jwk.Cache, error) {
	return jwk.NewCache(context.WithoutCancel(ctx), httprc.NewClient())
}

// RegisterJWKS adds url to cache without waiting for the first fetch: the
// caller primes it explicitly with its own retry budget, so a JWKS endpoint
// that is still coming up at boot is retried rather than failing Register.
func RegisterJWKS(ctx context.Context, cache *jwk.Cache, url string) error {
	return cache.Register(ctx, url, jwk.WithMinInterval(15*time.Minute), jwk.WithWaitReady(false))
}

// LookupJWKS returns the cached key set for url without fetching. Callers
// prime url before serving traffic, and the cache keeps the last good set
// across failed background refreshes.
func LookupJWKS(ctx context.Context, cache *jwk.Cache, url string) (jwk.Set, error) {
	ctx, cancel := context.WithTimeout(ctx, jwksLookupTimeout)
	defer cancel()
	return cache.Lookup(ctx, url)
}

// primeWithBackoff retries JWKS cache priming with exponential backoff until
// ctx is done or the refresh succeeds. The caller controls the deadline via
// ctx. On timeout the LAST refresh error is returned, not just ctx.Err() — a
// fast-failing 404 (realm missing) must not be reported as a network timeout.
func primeWithBackoff(ctx context.Context, cache *jwk.Cache, url string) error {
	delay := 2 * time.Second
	var lastErr error
	for {
		if _, err := cache.Refresh(ctx, url); err == nil {
			return nil
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("JWKS priming failed for %s (last error: %v): %w", url, lastErr, ctx.Err())
		case <-time.After(delay):
			if delay < 30*time.Second {
				delay *= 2
			}
		}
	}
}

// VerifyHeader extracts the bearer token from an Authorization header and
// verifies it. errMsg is "" on success.
func (a *Authenticator) VerifyHeader(r *http.Request) (claims Claims, errMsg string) {
	raw, errMsg := ExtractBearer(r.Header.Get("Authorization"))
	if errMsg != "" {
		return Claims{}, errMsg
	}
	return a.VerifyToken(r.Context(), raw)
}

// VerifyToken verifies a raw token string. ADR-0104 three-step protocol:
//  1. Parse without signature validation to read the iss claim.
//  2. Reject unknown issuers before any cryptographic work (allowlist gate).
//  3. Verify the token against that issuer's keyset only, re-asserting
//     jwt.WithIssuer — a forged iss that passes the allowlist still fails
//     the signature check against the genuine issuer's public keys.
func (a *Authenticator) VerifyToken(ctx context.Context, rawToken string) (claims Claims, errMsg string) {
	// Step 1: read iss without verifying signature.
	unverified, err := jwt.ParseInsecure([]byte(rawToken))
	if err != nil {
		return Claims{}, "invalid token: " + err.Error()
	}
	iss, _ := unverified.Issuer()
	if iss == "" {
		return Claims{}, "token missing iss claim"
	}

	// Step 2: allowlist gate — rejects unknown realms before any crypto.
	keys, err := a.getKeys(ctx, iss)
	if err != nil {
		return Claims{}, "untrusted issuer"
	}

	// Step 3: full verification against this issuer's keyset.
	return VerifyClaims(rawToken, keys, iss, a.audience)
}

// ExtractBearer pulls the raw JWT out of an Authorization header value.
// Returns ("", errMsg) on any malformation. Pure function.
func ExtractBearer(header string) (token, errMsg string) {
	if header == "" {
		return "", "missing Authorization header"
	}
	if !strings.HasPrefix(header, "Bearer ") {
		return "", "Authorization header must be 'Bearer <token>'"
	}
	rawToken := strings.TrimPrefix(header, "Bearer ")
	if rawToken == "" {
		return "", "empty bearer token"
	}
	return rawToken, ""
}

// VerifyClaims validates rawToken against a known key set (+ issuer, + optional
// audience) and extracts the partner identity. An empty issuer or audience
// skips that check. Pure function — testable with a self-signed key.
func VerifyClaims(rawToken string, keys jwk.Set, issuer, audience string) (claims Claims, errMsg string) {
	parseOpts := []jwt.ParseOption{
		jwt.WithKeySet(keys),
		jwt.WithValidate(true),
	}
	if issuer != "" {
		parseOpts = append(parseOpts, jwt.WithIssuer(issuer))
	}
	if audience != "" {
		parseOpts = append(parseOpts, jwt.WithAudience(audience))
	}
	token, err := jwt.Parse([]byte(rawToken), parseOpts...)
	if err != nil {
		return Claims{}, "invalid token: " + err.Error()
	}

	// Prefer the custom partner_id claim; fall back to subject.
	claims.PartnerID = stringClaim(token, "partner_id")
	if claims.PartnerID == "" {
		if sub, ok := token.Subject(); ok && sub != "" {
			claims.PartnerID = sub
		}
	}
	if claims.PartnerID == "" {
		return Claims{}, "token has no partner_id or sub claim"
	}

	// collective_id is required — fail closed if absent.
	claims.CollectiveID = stringClaim(token, "collective_id")
	if claims.CollectiveID == "" {
		return Claims{}, "token missing collective_id claim"
	}

	// preferred_username is best-effort (web shows it; gateway ignores it).
	claims.Username = stringClaim(token, "preferred_username")
	return claims, ""
}

// stringClaim returns a private claim's string value, or "" when the claim is
// absent or not a string (so a non-string claim fails closed as "missing").
func stringClaim(tok jwt.Token, name string) string {
	var s string
	if err := tok.Get(name, &s); err != nil {
		return ""
	}
	return s
}
