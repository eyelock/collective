// JWT authentication middleware for the gateway.
//
// Verification lives in libs/auth (ADR-0029/0031) — the gateway holds an
// *auth.Authenticator and this file is just the middleware that stamps the
// verified partner_id + collective_id into the request context for downstream
// handlers via authctx.PartnerID() / authctx.CollectiveSlug().
//
// Issuer + audience are configurable via OIDC_ISSUER_URL + OIDC_AUDIENCE
// environment variables (sensible Phase 1 defaults baked in).
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/lestrrat-go/jwx/v3/jwk"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Authenticator wraps the shared libs/auth verifier with the gateway's logger
// so the middleware can record backend failures.
type Authenticator struct {
	inner  *auth.Authenticator
	logger *slog.Logger

	// members refuses a verified token whose holder is no longer active.
	members auth.MemberLookup

	// Member session tokens (ADR-0045) are a second accepted identity: collective-
	// signed (not Keycloak), verified against the collective's own published JWKS.
	// Set via EnableMemberTokens once the signer exists; nil → only partner JWTs.
	memberKeys   jwk.Set
	memberIssuer string
}

// EnableMemberTokens lets the middleware also accept collective-issued member
// session tokens, verified against the collective's own JWKS (the signer's
// public key set). Called after the signer is created in main.
func (a *Authenticator) EnableMemberTokens(keys jwk.Set, issuer string) {
	a.memberKeys = keys
	a.memberIssuer = issuer
}

// NewAuthenticator prepares a JWKS cache for each trusted issuer (ADR-0104).
// Fails closed if any Keycloak endpoint is unreachable on startup.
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

// Middleware enforces JWT auth on every request that passes through it.
// Successful requests carry partner ID + collective ID slug in their context,
// plus the raw token so partner-initiated internal hops can forward it
// (ADR-0031 — registry validates the same token rather than trusting a
// derived ?caller=).
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, errMsg := auth.ExtractBearer(r.Header.Get("Authorization"))
		if errMsg == "" {
			if partnerID, slug, username, ok := a.verify(r.Context(), raw); ok {
				status, reason, err := a.members.Admit(r.Context(), partnerID, slug)
				if status == 0 {
					ctx := authctx.WithIdentity(r.Context(), partnerID, slug, raw, username)
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
				if err != nil {
					a.logger.Error("member lookup failed", "err", err)
				}
				httpx.RespondJSON(w, status, map[string]string{"status": "denied", "reason": reason})
				return
			}
			errMsg = "invalid token"
		}
		httpx.RespondJSON(w, http.StatusUnauthorized, map[string]string{
			"status": "denied",
			"reason": errMsg,
		})
	})
}

// verify accepts either token kind and returns the identity it carries.
func (a *Authenticator) verify(ctx context.Context, raw string) (partnerID, collectiveSlug, username string, ok bool) {
	// 1. Keycloak partner JWT (the common path).
	if a.inner != nil {
		if claims, e := a.inner.VerifyToken(ctx, raw); e == "" {
			return claims.PartnerID, claims.CollectiveID, claims.Username, true
		}
	}
	// 2. Collective-issued member session token (invited members, ADR-0045).
	//    collective_id downstream is the slug, matching the partner-JWT path.
	if a.memberKeys != nil {
		if mc, e := auth.VerifyMemberToken(raw, a.memberKeys, a.memberIssuer); e == "" {
			return mc.PartnerID, mc.CollectiveSlug, mc.Username, true
		}
	}
	return "", "", "", false
}

// identityTryer is the seam handleStatus (ADR-0174) depends on instead of
// the concrete *Authenticator — lets tests fake identity resolution without
// minting real JWTs.
type identityTryer interface {
	TryIdentify(r *http.Request) (partnerID, collectiveSlug string, ok bool)
}

// TryIdentify attempts the same verification chain as Middleware (Keycloak
// partner JWT, then collective-issued member token) but never writes an error
// response — it reports ok=false on any failure (missing header, expired
// token, wrong issuer, inactive member). For endpoints where an unauthenticated caller is a
// legitimate, intended tier rather than an error case (e.g. GET /v1/status,
// ADR-0174), not a partial/degraded version of Middleware's fail-closed 401.
func (a *Authenticator) TryIdentify(r *http.Request) (partnerID, collectiveSlug string, ok bool) {
	raw, errMsg := auth.ExtractBearer(r.Header.Get("Authorization"))
	if errMsg != "" {
		return "", "", false
	}
	partnerID, collectiveSlug, _, ok = a.verify(r.Context(), raw)
	if !ok {
		return "", "", false
	}
	if status, _, err := a.members.Admit(r.Context(), partnerID, collectiveSlug); status != 0 {
		if err != nil {
			a.logger.Error("member lookup failed", "err", err)
		}
		return "", "", false
	}
	return partnerID, collectiveSlug, true
}
