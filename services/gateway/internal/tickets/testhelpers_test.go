package tickets

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

var errTest = errors.New("boom")

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go / handlers_tickets_test.go (this package can't import
// package main) — same pattern as every other domain move in this ADR (see
// internal/schedule/testhelpers_test.go).

const (
	vCaller   = "11111111-1111-1111-1111-111111111111"
	vSlug     = "c0"
	vUUID     = "22222222-2222-2222-2222-222222222222"
	vUsername = "test-user"

	authzProject  = "44444444-4444-4444-4444-444444444444"
	authzSource   = "55555555-5555-5555-5555-555555555555"
	authzStranger = "66666666-6666-6666-6666-666666666666"
	authzAgent    = "77777777-7777-7777-7777-777777777777"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", vUsername)
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// fakeResolver stands in for *collective.Cache.
type fakeResolver struct {
	id  string
	err error
}

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return f.id, f.err }

func happyResolver() fakeResolver { return fakeResolver{id: "c-uuid"} }

// fakePermissionChecker fakes the registry RBAC decision seam (ADR-0087).
// nil allowed → every check passes; otherwise keyed permission|scopeType|scopeID.
type fakePermissionChecker struct {
	allowed map[string]bool
	err     error
	calls   int
}

func (f *fakePermissionChecker) HasPermission(_ context.Context, _, _, permission, scopeType, scopeID string) (bool, error) {
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	if f.allowed == nil {
		return true, nil
	}
	return f.allowed[permission+"|"+scopeType+"|"+scopeID], nil
}

// fakePartyChecker fakes the internal parties read (ADR-0084/0087).
// nil parties → everyone is a party; otherwise keyed kind|id → member set.
type fakePartyChecker struct {
	parties map[string][]string
	err     error
	calls   int
}

func (f *fakePartyChecker) IsParty(_ context.Context, _, kind, id, partnerID string) (bool, error) {
	f.calls++
	if f.err != nil {
		return false, f.err
	}
	if f.parties == nil {
		return true, nil
	}
	for _, p := range f.parties[kind+"|"+id] {
		if p == partnerID {
			return true, nil
		}
	}
	return false, nil
}

// fakeSupersession fakes SupersessionChecker — the transitions domain's
// freeze-gate check, mirroring internal/consultancy's identical fake.
type fakeSupersession struct {
	superseded bool
	reason     string
	err        error
}

func (f *fakeSupersession) RungSupersededError(_ context.Context, _, _, _ string) (bool, string, error) {
	return f.superseded, f.reason, f.err
}

// fakeBindingsMirror fakes BindingsMirror — the mirror/close/status fan-out
// and adapter-badge lookup a real ticketsBindingsAdapter forwards to the
// still-flat bindings domain (binding_fanout.go, not moved).
type fakeBindingsMirror struct {
	commentCalls int
	statusCalls  int
	closeCalls   int
	lastStatus   string
	adapters     []string
	badge        string
}

func (f *fakeBindingsMirror) MirrorTaskComment(_ context.Context, _, _, _, _ string) {
	f.commentCalls++
}

func (f *fakeBindingsMirror) MirrorTaskStatus(_ context.Context, _, _, spineStatus string) {
	f.statusCalls++
	f.lastStatus = spineStatus
}

func (f *fakeBindingsMirror) MirrorTaskClose(_ context.Context, _, _ string) {
	f.closeCalls++
}

func (f *fakeBindingsMirror) TaskScopeAdapters(_ context.Context, _, _ string) ([]string, string) {
	return f.adapters, f.badge
}

// fakeExternalAuthorsResolver fakes ExternalAuthorsResolver — the
// external_authors domain's read-time author resolution (ADR-0135).
type fakeExternalAuthorsResolver struct {
	hits  map[string]inbound.ResolvedAuthor // by address
	asked []inbound.ExternalAuthorRef
}

func (f *fakeExternalAuthorsResolver) ResolveRowAuthors(_ context.Context, _ string, refs []inbound.ExternalAuthorRef) map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor {
	out := map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{}
	for _, ref := range refs {
		f.asked = append(f.asked, ref)
		if ra, ok := f.hits[ref.Address]; ok {
			out[ref] = ra
		}
	}
	return out
}
