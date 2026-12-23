package main

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Shared test scaffolding for the ADR-0030 handler seams. The production
// handlers pull caller identity from request context (set by the auth
// middleware) and resolve the collective slug via the collective.Resolver
// seam — so unit tests stamp the context directly and inject a fakeResolver,
// no JWT or Postgres required.

const (
	vCaller   = "11111111-1111-1111-1111-111111111111"
	vSlug     = "c0"
	vUUID     = "22222222-2222-2222-2222-222222222222"
	vUsername = "test-user" // stamped by ctxReq — ADR-0150 platform-admin checks need a non-empty username
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeResolver stands in for *collective.Cache. id is returned for any slug;
// err drives the callerCollectiveUUID 401 branch.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

// happyResolver resolves every slug to a fixed UUID.
func happyResolver() fakeResolver { return fakeResolver{id: "c-uuid"} }

// ctxReq builds a request carrying caller identity in context (as the auth
// middleware would) plus optional path values.
func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", vUsername)
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// fakePerms satisfies perms.Checker — the RBAC decision seam. Used across
// several domains' package-main-side tests (llm_config_test.go, status_test.go);
// formerly lived in binding_store_test.go, moved here (rather than to
// internal/bindings, which has its own copy) when bindings moved (ADR-0179
// Tier 2 slice 9) since it still has non-bindings callers.
type fakePerms struct {
	allow bool
	err   error
	calls [][3]string // permission, scope_type, scope_id
}

func (f *fakePerms) HasPermission(_ context.Context, _, _, permission, scopeType, scopeID string) (bool, error) {
	f.calls = append(f.calls, [3]string{permission, scopeType, scopeID})
	return f.allow, f.err
}
