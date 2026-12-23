// Package authctx holds the request-scoped identity accessors the gateway's
// auth middleware stamps into context. Split out (ADR-0176 Tier 0) so any
// domain that only needs to read the caller's identity can import this leaf
// package instead of package main — the same reason libs/httpx exists.
package authctx

import "context"

type key int

const (
	partnerIDKey key = iota
	collectiveSlugKey
	tokenKey
	usernameKey
)

// WithIdentity stamps a verified caller's identity into ctx. Called once by
// the auth middleware after successful verification (Keycloak partner JWT or
// a collective-issued member token, ADR-0045).
func WithIdentity(ctx context.Context, partnerID, collectiveSlug, token, username string) context.Context {
	ctx = context.WithValue(ctx, partnerIDKey, partnerID)
	ctx = context.WithValue(ctx, collectiveSlugKey, collectiveSlug)
	ctx = context.WithValue(ctx, tokenKey, token)
	ctx = context.WithValue(ctx, usernameKey, username)
	return ctx
}

// PartnerID extracts the partner ID placed into context by the middleware.
func PartnerID(ctx context.Context) string {
	v, _ := ctx.Value(partnerIDKey).(string)
	return v
}

// CollectiveSlug extracts the collective slug ("c0") placed into context by
// the middleware. Resolve to a UUID via the collectives table for SQL scoping.
func CollectiveSlug(ctx context.Context) string {
	v, _ := ctx.Value(collectiveSlugKey).(string)
	return v
}

// WithToken stamps just the raw bearer token into ctx — for call sites that
// verify a token outside the normal Middleware flow (e.g. a route registered
// unwrapped because anonymous is a legitimate tier) and need to forward it
// without claiming to know the caller's other identity fields.
func WithToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, tokenKey, token)
}

// Token returns the raw verified bearer token stamped by the middleware, for
// forwarding on internal partner-initiated hops.
func Token(ctx context.Context) string {
	v, _ := ctx.Value(tokenKey).(string)
	return v
}

// Username extracts the caller's username (preferred_username) placed into
// context by the middleware. It is for display and audit only: it is unique
// only within one collective, so a gate uses the collective and partner id
// (ADR-0150). May be empty (best-effort claim).
func Username(ctx context.Context) string {
	v, _ := ctx.Value(usernameKey).(string)
	return v
}
