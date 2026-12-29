// Shared test scaffolding, mirroring package main's seam_test.go / the
// pattern used by every other moved domain's own tests (e.g.
// internal/integrations/seam_test.go) — a fresh, package-local copy since
// this package can't reach package main's fakes.
package forums

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
	"github.com/eyelock/collective/services/gateway/internal/outboxemit"
)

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

// fakeAccessResolver fakes AccessResolver.
type fakeAccessResolver struct {
	agent   Agent
	allowed bool
	err     error
}

func (f fakeAccessResolver) ResolveAccess(_ context.Context, _, _, _ string) (Agent, bool, error) {
	return f.agent, f.allowed, f.err
}

// fakeAgentInvoker fakes AgentInvoker.
type fakeAgentInvoker struct {
	result json.RawMessage
	status string
	usage  *outboxemit.Usage
	calls  int
	// notRun makes the fake say that no run was made.
	notRun bool
}

func (f *fakeAgentInvoker) Invoke(_ context.Context, _ Agent, _, _ string, _ json.RawMessage, _ string) (json.RawMessage, string, *outboxemit.Usage, bool) {
	f.calls++
	return f.result, f.status, f.usage, !f.notRun
}

// fakeSkills fakes SkillContextComposer.
type fakeSkills struct{}

func (fakeSkills) ComposeSkillsContext(_ context.Context, _, _ string) string { return "" }

// fakeBindings fakes BindingsGateway.
type fakeBindings struct {
	listResult  []BindingRef
	listErr     error
	owns        bool
	manage      bool
	authzErr    error
	mirrorCalls int
}

func (f *fakeBindings) ListBindingsForDiscussion(_ context.Context, _, _ string) ([]BindingRef, error) {
	return f.listResult, f.listErr
}
func (f *fakeBindings) MirrorDiscussionViaBindings(_ context.Context, _, _, _, _, _, _ string) {
	f.mirrorCalls++
}
func (f *fakeBindings) ForumBindingAuthz(_ context.Context, _, _, _, _ string) (bool, bool, error) {
	return f.owns, f.manage, f.authzErr
}

// fakeExternalAuthors fakes ExternalAuthorsResolver — identity passthrough by
// default (no external starters/authors to resolve in these tests).
type fakeExternalAuthors struct {
	hits  map[string]inbound.ResolvedAuthor // by address
	asked *[]inbound.ExternalAuthorRef
}

func (fakeExternalAuthors) ResolveExternalStarters(_ context.Context, _ string, ds []DiscussionSummary) []DiscussionSummary {
	return ds
}
func (f fakeExternalAuthors) ResolveRowAuthors(_ context.Context, _ string, refs []inbound.ExternalAuthorRef) map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor {
	out := map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor{}
	for _, ref := range refs {
		if f.asked != nil {
			*f.asked = append(*f.asked, ref)
		}
		if ra, ok := f.hits[ref.Address]; ok {
			out[ref] = ra
		}
	}
	return out
}

// fakeOutbox fakes OutboxEmitter.
type fakeOutbox struct {
	calls int
	err   error
}

func (f *fakeOutbox) EmitOutbox(_ context.Context, _, _ string, _ outboxemit.Agent, _, _ string, _, _ json.RawMessage, _ string, _ any, _ *outboxemit.Usage) (string, error) {
	f.calls++
	return "outbox-id", f.err
}

// fakeSlack fakes slackmirror.Poster.
type fakeSlack struct {
	channel, thread, text, username string
	calls                           int
	postAsCalls                     int
	ts                              string
	err                             error
	postAsErr                       error
}

func (f *fakeSlack) Post(_ context.Context, ch, thread, text string) (string, error) {
	f.calls++
	f.channel, f.thread, f.text = ch, thread, text
	return f.ts, f.err
}

func (f *fakeSlack) PostAs(_ context.Context, ch, thread, text, username string) (string, error) {
	f.postAsCalls++
	f.username = username
	if f.postAsErr != nil {
		return "", f.postAsErr
	}
	f.channel, f.thread, f.text = ch, thread, text
	return f.ts, f.err
}
