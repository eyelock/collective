// JWT authentication middleware for the registry (ADR-0031).
//
// Partner-initiated calls now arrive with the partner's verified JWT forwarded
// by the gateway (and web), so the registry validates it locally via libs/auth
// and takes caller + collective identity from the token instead of trusting
// bare ?caller=/?collective_id= query params.
//
// Three route classes:
//   - /health          — no auth.
//   - the routes in publicRoutes — OPTIONAL auth: a token, if present, is
//     verified and its collective stamped; absent, the request falls through
//     (collective then comes from the ?collective_id= query, as before).
//   - everything else  — auth REQUIRED; caller + collective come from the token.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/lestrrat-go/jwx/v3/jwk"

	"github.com/eyelock/collective/libs/auth"
)

type ctxKey int

const (
	ctxKeyPartnerID ctxKey = iota
	ctxKeyCollectiveSlug
)

// Authenticator wraps the shared libs/auth verifier with the registry's logger.
type Authenticator struct {
	inner  *auth.Authenticator
	logger *slog.Logger

	// members refuses a verified token whose holder is no longer active.
	members auth.MemberLookup

	// Member session tokens (ADR-0045) — collective-issued identities for invited
	// members. Verified against the collective's published JWKS (the gateway's
	// well-known endpoint), cached + refreshed like Keycloak's. nil until enabled.
	memberCache   *jwk.Cache
	memberJWKSURL string
	memberIssuer  string
}

// EnableMemberTokens primes a JWKS cache from the collective's published key set
// (the gateway's well-known endpoint) so the registry can verify member session
// tokens forwarded on the gateway→registry hop. Fails closed if the JWKS is
// unreachable at startup — the registry must not come up half-trusting member
// identities it can't verify.
//
// fetchBase decouples where the JWKS is fetched from what `iss` is asserted to
// be (the OIDC_JWKS_BASE_URL treatment): in prod the issuer is the gateway's
// public URL while the fetch goes over the internal compose network, so registry
// boot doesn't depend on Caddy/ACME. Empty fetchBase falls back to the issuer.
// After priming, the gateway's advertised issuer is cross-checked against the
// configured one — issuer config skew kills the boot, not the first standing check.
func (a *Authenticator) EnableMemberTokens(ctx context.Context, issuer, fetchBase string) error {
	if fetchBase == "" {
		fetchBase = issuer
	}
	jwksURL := strings.TrimRight(fetchBase, "/") + "/v1/.well-known/jwks.json"
	cache, err := auth.NewJWKSCache(ctx)
	if err != nil {
		return err
	}
	if err := auth.RegisterJWKS(ctx, cache, jwksURL); err != nil {
		return err
	}
	// The gateway (which publishes this JWKS) is a concurrent peer at boot —
	// retry the prime so a normal startup race doesn't crash the registry, but
	// still fail closed if the gateway is genuinely unreachable. Background
	// refresh thereafter picks up dev key rotation (ephemeral signer per boot).
	for attempt := 0; attempt < memberJWKSPrimeAttempts; attempt++ {
		if _, err = cache.Refresh(ctx, jwksURL); err == nil {
			if err := a.crossCheckIssuer(ctx, fetchBase, issuer); err != nil {
				return err
			}
			a.memberCache = cache
			a.memberJWKSURL = jwksURL
			a.memberIssuer = issuer
			return nil
		}
		a.logger.Warn("collective JWKS not ready, retrying", "url", jwksURL, "attempt", attempt+1, "err", err)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(memberJWKSPrimeInterval):
		}
	}
	return err
}

// crossCheckIssuer compares the issuer the gateway advertises (what it actually
// mints into `iss`) against the issuer this registry is configured to assert.
// A mismatch means every call-token/member-token verification would 401
// (issue #218), so it fails the boot with both values named.
// A gateway that doesn't serve the endpoint yet is tolerated with a warning.
func (a *Authenticator) crossCheckIssuer(ctx context.Context, fetchBase, issuer string) error {
	configURL := strings.TrimRight(fetchBase, "/") + "/v1/.well-known/collective-configuration"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, configURL, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("issuer cross-check fetch failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound {
		a.logger.Warn("gateway does not advertise its issuer, skipping cross-check", "url", configURL)
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("issuer cross-check: %s returned %d", configURL, resp.StatusCode)
	}
	var cfg struct {
		Issuer string `json:"issuer"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&cfg); err != nil {
		return fmt.Errorf("issuer cross-check: decoding %s: %w", configURL, err)
	}
	if cfg.Issuer != issuer {
		return fmt.Errorf("issuer config skew: gateway mints iss=%q but COLLECTIVE_ISSUER=%q — every call-token/member-token verification would fail (set COLLECTIVE_ISSUER to the gateway's public URL, see #218)", cfg.Issuer, issuer)
	}
	return nil
}

const (
	memberJWKSPrimeAttempts = 30
	memberJWKSPrimeInterval = time.Second
)

// verifyMember attempts member-token verification against the cached collective
// JWKS. Returns ("", "") when member tokens are not enabled or the token isn't
// a valid member token, so the caller falls through to the 401.
func (a *Authenticator) verifyMember(r *http.Request, raw string) (partnerID, collectiveSlug string) {
	if a.memberCache == nil {
		return "", ""
	}
	keys, err := auth.LookupJWKS(r.Context(), a.memberCache, a.memberJWKSURL)
	if err != nil {
		return "", ""
	}
	mc, errMsg := auth.VerifyMemberToken(raw, keys, a.memberIssuer)
	if errMsg != "" {
		return "", ""
	}
	return mc.PartnerID, mc.CollectiveSlug
}

// VerifyCallToken validates a collective-signed call-token (ADR-0026) against the
// cached collective JWKS — the same key set the member-token path uses (the
// gateway publishes both at COLLECTIVE_ISSUER's well-known endpoint). This is the
// registry's first service-to-service auth: the internal parties read (ADR-0084)
// is guarded by it, modelled on the gateway's internal-dispatch guard. Fails
// closed when member-token trust isn't enabled or the JWKS is unreachable.
func (a *Authenticator) VerifyCallToken(r *http.Request, raw, audience string) (auth.CallTokenClaims, bool) {
	if a.memberCache == nil {
		return auth.CallTokenClaims{}, false
	}
	keys, err := auth.LookupJWKS(r.Context(), a.memberCache, a.memberJWKSURL)
	if err != nil {
		a.logger.Warn("call-token JWKS fetch failed", "url", a.memberJWKSURL, "err", err)
		return auth.CallTokenClaims{}, false
	}
	claims, errMsg := auth.VerifyCallToken(raw, keys, a.memberIssuer, audience)
	if errMsg != "" {
		// The caller only sees a bool → 401; without this the verify reason
		// (e.g. "iss not satisfied", #218) is invisible in any log.
		a.logger.Warn("call-token verification failed", "reason", errMsg, "audience", audience, "issuer", a.memberIssuer)
		return auth.CallTokenClaims{}, false
	}
	return claims, true
}

// NewAuthenticator primes a JWKS cache for each trusted issuer (ADR-0104).
// Fails closed if any Keycloak endpoint is unreachable at startup.
func NewAuthenticator(ctx context.Context, issuers []string, audience string, members auth.MemberLookup, logger *slog.Logger) (*Authenticator, error) {
	if members == nil {
		return nil, errors.New("member lookup is required")
	}
	inner, err := auth.NewMulti(ctx, issuers, audience)
	if err != nil {
		return nil, err
	}
	return &Authenticator{inner: inner, members: members, logger: logger}, nil
}

// publicRoutes lists every route served without a token, each with its method.
// Every other route asks for one. Public here does not mean unchecked: the
// invitation and git handlers verify their own credential.
var publicRoutes = []string{
	"GET /health",

	// Marketplace and bundle reads: YNH consumes these without a partner token.
	"GET /v1/marketplace.json",
	"GET /v1/partners/{username}/marketplace.json",
	"GET /v1/agents/{id}/bundle",

	// The magic-link path: the invitee has no partner JWT yet, so the single-use
	// invite token in the body is the credential, validated by the handler
	// (ADR-0045). Describe is the read-only peek the gateway uses before
	// creating the Keycloak login (ADR-0120).
	"POST /v1/internal/invitations/accept",
	"POST /v1/invitations/describe",

	// FR71 — unauthenticated collective capability profile.
	"GET /v1/public/collective",

	// Git smart HTTP + ZIP download use HTTP Basic auth (PAT), not JWTs. Auth is
	// handled inside the handler via LookupToken.
	"GET /git/.well-known/signing-key",
	"GET /git/{collective}/{slug}/{plugin_id}/info/refs",
	"POST /git/{collective}/{slug}/{plugin_id}/git-upload-pack",
	"GET /git/{collective}/{slug}/{plugin_id}",
	"GET /git/{collective}/{slug}/info/refs",
	"POST /git/{collective}/{slug}/git-upload-pack",
	"GET /git/{collective}/{slug}",
}

// publicMux matches a request against publicRoutes with the same rules the
// router uses. Its handlers are never called.
var publicMux = func() *http.ServeMux {
	mux := http.NewServeMux()
	for _, pattern := range publicRoutes {
		mux.Handle(pattern, http.NotFoundHandler())
	}
	return mux
}()

// isPublicRoute reports whether the request's method and path are listed in
// publicRoutes.
func isPublicRoute(r *http.Request) bool {
	_, pattern := publicMux.Handler(r)
	return pattern != ""
}

// Middleware enforces the route-class auth policy and stamps the verified
// partner_id + collective slug into the request context.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		header := r.Header.Get("Authorization")
		if header == "" {
			if isPublicRoute(r) {
				next.ServeHTTP(w, r) // anonymous public read
				return
			}
			respondJSON(w, http.StatusUnauthorized, map[string]string{
				"status": "denied", "reason": "missing Authorization header",
			})
			return
		}
		// Git smart-HTTP paths use HTTP Basic auth (PAT), not Bearer JWTs.
		// Let the handler validate the PAT via LookupToken.
		if strings.HasPrefix(r.URL.Path, "/git/") {
			next.ServeHTTP(w, r)
			return
		}
		// Internal service-to-service reads carry a collective-signed call-token,
		// not a partner/member JWT (ADR-0084). The handler verifies it itself
		// (audience-scoped); skip the JWT path so the call-token isn't rejected here.
		if strings.HasPrefix(r.URL.Path, "/v1/internal/") {
			next.ServeHTTP(w, r)
			return
		}
		raw, errMsg := auth.ExtractBearer(header)
		if errMsg == "" {
			var pid, slug string
			// Keycloak partner JWT (the common path).
			if claims, e := a.inner.VerifyToken(r.Context(), raw); e == "" {
				pid, slug = claims.PartnerID, claims.CollectiveID
			} else {
				// Collective-issued member session token (forwarded on the
				// gateway→registry hop for an invited member, ADR-0045).
				pid, slug = a.verifyMember(r, raw)
			}
			if pid != "" {
				status, reason, err := a.members.Admit(r.Context(), pid, slug)
				if status != 0 {
					if err != nil {
						a.logger.Error("member lookup failed", "err", err)
					}
					respondJSON(w, status, map[string]string{"status": "denied", "reason": reason})
					return
				}
				ctx := context.WithValue(r.Context(), ctxKeyPartnerID, pid)
				ctx = context.WithValue(ctx, ctxKeyCollectiveSlug, slug)
				next.ServeHTTP(w, r.WithContext(ctx))
				return
			}
			errMsg = "invalid token"
		}
		respondJSON(w, http.StatusUnauthorized, map[string]string{
			"status": "denied", "reason": errMsg,
		})
	})
}

// callerFromContext returns the verified partner_id stamped by the middleware.
func callerFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyPartnerID).(string)
	return v
}

// collectiveSlugFromContext returns the verified collective slug stamped by the
// middleware (empty on anonymous public reads).
func collectiveSlugFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyCollectiveSlug).(string)
	return v
}
