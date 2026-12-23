// JWT authentication middleware for the meter (ADR-0031).
//
// /v1/usage is partner-initiated (web reads it on the logged-in Partner's
// behalf). The caller's verified JWT is forwarded, so the meter validates it
// locally via libs/auth and scopes the query to the token's collective rather
// than trusting a ?collective_id= query param. /health stays open.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/eyelock/collective/libs/auth"
)

type ctxKey int

const (
	ctxKeyCollectiveSlug ctxKey = iota
	ctxKeyPartnerID
)

// Authenticator wraps the shared libs/auth verifier with the meter's logger.
type Authenticator struct {
	inner  *auth.Authenticator
	logger *slog.Logger

	// members refuses a verified token whose holder is no longer active.
	members auth.MemberLookup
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

// Middleware enforces JWT auth on everything except /health and stamps the
// verified collective slug into the request context.
func (a *Authenticator) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/health" {
			next.ServeHTTP(w, r)
			return
		}
		claims, errMsg := a.inner.VerifyHeader(r)
		if errMsg != "" {
			respondJSON(w, http.StatusUnauthorized, map[string]string{
				"status": "denied", "reason": errMsg,
			})
			return
		}
		if status, reason, err := a.members.Admit(r.Context(), claims.PartnerID, claims.CollectiveID); status != 0 {
			if err != nil {
				a.logger.Error("member lookup failed", "err", err)
			}
			respondJSON(w, status, map[string]string{"status": "denied", "reason": reason})
			return
		}
		ctx := context.WithValue(r.Context(), ctxKeyCollectiveSlug, claims.CollectiveID)
		ctx = context.WithValue(ctx, ctxKeyPartnerID, claims.PartnerID)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// collectiveSlugFromContext returns the verified collective slug stamped by the
// middleware.
func collectiveSlugFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyCollectiveSlug).(string)
	return v
}

// callerFromContext returns the verified partner_id stamped by the middleware.
func callerFromContext(ctx context.Context) string {
	v, _ := ctx.Value(ctxKeyPartnerID).(string)
	return v
}
