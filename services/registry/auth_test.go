package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestIsPublicPath(t *testing.T) {
	cases := []struct {
		path string
		want bool
	}{
		{"/v1/marketplace.json", true},
		{"/v1/partners/alice/marketplace.json", true},
		{"/v1/agents/abc-123/bundle", true},
		{"/v1/agents/abc-123/acls", false},
		{"/v1/workspaces/team-x", false},
		{"/v1/agents", false},
		{"/health", false}, // /health is handled before isPublicPath in Middleware
		{"/v1/partners/alice/agents", false},
		{"/git/alice/my-workspace/info/refs", true},
		{"/git/alice/my-workspace/git-upload-pack", true},
		{"/git/alice/my-workspace", true},
		{"/v1/public/collective", true},           // FR71 — unauthenticated collective profile
		{"/v1/internal/invitations/accept", true}, // anonymous: the invite token in the body is the credential
		{"/v1/invitations/describe", true},
		{"/v1/invitations/accept", false}, // old path — route moved under /v1/internal (ADR-0157)
	}
	for _, c := range cases {
		if got := isPublicPath(c.path); got != c.want {
			t.Errorf("isPublicPath(%q) = %v, want %v", c.path, got, c.want)
		}
	}
}

func TestCallerFromContext(t *testing.T) {
	if got := callerFromContext(context.Background()); got != "" {
		t.Errorf("empty ctx: got %q, want empty", got)
	}
	ctx := context.WithValue(context.Background(), ctxKeyPartnerID, "p-123")
	if got := callerFromContext(ctx); got != "p-123" {
		t.Errorf("stamped ctx: got %q, want p-123", got)
	}
}

func TestCollectiveSlugFromContext(t *testing.T) {
	if got := collectiveSlugFromContext(context.Background()); got != "" {
		t.Errorf("empty ctx: got %q, want empty", got)
	}
	ctx := context.WithValue(context.Background(), ctxKeyCollectiveSlug, "c0")
	if got := collectiveSlugFromContext(ctx); got != "c0" {
		t.Errorf("stamped ctx: got %q, want c0", got)
	}
}

// TestMiddleware_HealthBypass verifies /health is served without auth.
func TestMiddleware_HealthBypass(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if !served {
		t.Error("/health should bypass auth")
	}
}

// TestMiddleware_PublicPathNoHeader verifies public paths pass without a token.
func TestMiddleware_PublicPathNoHeader(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/marketplace.json", nil))
	if !served {
		t.Error("public marketplace path should pass without Authorization header")
	}
}

// TestMiddleware_MissingHeaderNonPublic verifies a missing header on a protected path → 401.
func TestMiddleware_MissingHeaderNonPublic(t *testing.T) {
	a := &Authenticator{logger: discardLogger()}
	served := false
	h := a.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { served = true }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/agents", nil))
	if served || rec.Code != http.StatusUnauthorized {
		t.Errorf("missing header on protected path: served=%v code=%d, want 401+unserved", served, rec.Code)
	}
}
