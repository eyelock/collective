package integrations

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// Shared test scaffolding, mirroring package main's seam_test.go / the
// pattern used by every other moved domain's own tests (e.g.
// internal/containers/containers_test.go) — a fresh, package-local copy
// since this package can't reach package main's fakes.

const (
	vCaller = "11111111-1111-1111-1111-111111111111"
	vSlug   = "c0"
	vUUID   = "22222222-2222-2222-2222-222222222222"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeResolver fakes collective.Resolver.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

func happyResolver() fakeResolver { return fakeResolver{id: "c-uuid"} }

// fakePerms fakes perms.Checker.
type fakePerms struct {
	allow bool
	err   error
}

func (f *fakePerms) HasPermission(_ context.Context, _, _, _, _, _ string) (bool, error) {
	return f.allow, f.err
}

// fakeKeyValidator fakes KeyValidator — the narrow seam onto the not-yet-
// moved llm/llm_core domain.
type fakeKeyValidator struct {
	err error
}

func (f fakeKeyValidator) ValidateKey(_ context.Context, _, _ string) error { return f.err }

// ctxReq builds a request carrying caller identity in context (as the auth
// middleware would) plus optional path values.
func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "test-user")
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}
