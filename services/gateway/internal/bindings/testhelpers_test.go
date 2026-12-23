package bindings

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"

	"github.com/eyelock/collective/services/gateway/internal/inbound"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/forums"
	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/perms"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// Shared test scaffolding, duplicated rather than imported from package
// main's seam_test.go / binding_store_test.go (this package can't import
// package main) — same pattern as every other domain move in this ADR (see
// internal/tickets/testhelpers_test.go).

const (
	vCaller   = "11111111-1111-1111-1111-111111111111"
	vSlug     = "c0"
	vUUID     = "22222222-2222-2222-2222-222222222222"
	vUsername = "test-user"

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

// fakePerms satisfies perms.Checker — the RBAC decision seam.
type fakePerms struct {
	allow bool
	err   error
	calls [][3]string // permission, scope_type, scope_id
}

func (f *fakePerms) HasPermission(_ context.Context, _, _, permission, scopeType, scopeID string) (bool, error) {
	f.calls = append(f.calls, [3]string{permission, scopeType, scopeID})
	return f.allow, f.err
}

// scopedPerms answers per scope_type — owner vs admin distinction tests.
type scopedPerms struct{ channel, collective bool }

func (f *scopedPerms) HasPermission(_ context.Context, _, _, _, scopeType, _ string) (bool, error) {
	if scopeType == "channel" {
		return f.channel, nil
	}
	return f.collective, nil
}

// fakeBindingStore satisfies Store for handler unit tests.
type fakeBindingStore struct {
	discBindings  []DiscussionBinding
	discListErr   error
	discCreateID  string
	discCreateErr error
	discDeleteErr error

	taskBindings  []TaskBinding
	taskListErr   error
	taskCreateID  string
	taskCreateErr error
	taskDeleteErr error
	// binding → ticket resolution for the delete guard (ADR-0087 §5)
	taskBindingTicket    string
	taskBindingFound     bool
	taskBindingTicketErr error

	scopeType  string
	scopeID    string
	scopeFound bool
	scopeErr   error

	createdDiscScopeType   string
	createdDiscAdapterType string
	createdDiscExternalRef string
	createdDiscIsPrimary   bool
	deletedDiscID          string

	updatedTaskBindingID   string
	updatedTaskBindingRef  string
	taskUpdateRefErr       error
	createdTaskAdapterType string
	createdTaskIsPrimary   bool
	deletedTaskID          string
}

var _ Store = (*fakeBindingStore)(nil)

func (f *fakeBindingStore) ListDiscussionBindings(_ context.Context, _, _, _ string) ([]DiscussionBinding, error) {
	return f.discBindings, f.discListErr
}
func (f *fakeBindingStore) ListBindingsForDiscussion(_ context.Context, _, _ string) ([]DiscussionBinding, error) {
	return f.discBindings, f.discListErr
}
func (f *fakeBindingStore) CreateDiscussionBinding(_ context.Context, _, scopeType, _, adapterType, externalRef string, isPrimary bool, _, _ *string, _ bool) (string, error) {
	f.createdDiscScopeType = scopeType
	f.createdDiscAdapterType = adapterType
	f.createdDiscExternalRef = externalRef
	f.createdDiscIsPrimary = isPrimary
	return f.discCreateID, f.discCreateErr
}
func (f *fakeBindingStore) DiscussionBindingScope(_ context.Context, _, _ string) (string, string, bool, error) {
	return f.scopeType, f.scopeID, f.scopeFound, f.scopeErr
}
func (f *fakeBindingStore) DeleteDiscussionBinding(_ context.Context, _, id string) error {
	f.deletedDiscID = id
	return f.discDeleteErr
}
func (f *fakeBindingStore) ListTaskBindings(_ context.Context, _, _ string) ([]TaskBinding, error) {
	return f.taskBindings, f.taskListErr
}
func (f *fakeBindingStore) CreateTaskBinding(_ context.Context, _, _, adapterType, _ string, isPrimary bool, _, _ *string, _ bool) (string, error) {
	f.createdTaskAdapterType = adapterType
	f.createdTaskIsPrimary = isPrimary
	return f.taskCreateID, f.taskCreateErr
}
func (f *fakeBindingStore) DeleteTaskBinding(_ context.Context, _, id string) error {
	f.deletedTaskID = id
	return f.taskDeleteErr
}
func (f *fakeBindingStore) UpdateTaskBindingExternalRef(_ context.Context, _, bindingID, externalRef string) error {
	f.updatedTaskBindingID = bindingID
	f.updatedTaskBindingRef = externalRef
	return f.taskUpdateRefErr
}
func (f *fakeBindingStore) TaskBindingTicket(_ context.Context, _, _ string) (string, bool, error) {
	return f.taskBindingTicket, f.taskBindingFound, f.taskBindingTicketErr
}

// fakeForumStore satisfies forums.Store — duplicated from package main's
// forums_fake_test.go (this package can't import package main).
type fakeForumStore struct {
	getDisc    forums.DiscussionSummary
	getDiscErr error
}

var _ forums.Store = (*fakeForumStore)(nil)

func (f *fakeForumStore) ListForums(context.Context, string) ([]forums.ForumSummary, error) {
	return nil, nil
}
func (f *fakeForumStore) GetForum(context.Context, string, string) (forums.ForumSummary, error) {
	return forums.ForumSummary{}, nil
}
func (f *fakeForumStore) ListDiscussions(context.Context, string, string) ([]forums.DiscussionSummary, error) {
	return nil, nil
}
func (f *fakeForumStore) GetDiscussion(context.Context, string, string) (forums.DiscussionSummary, error) {
	return f.getDisc, f.getDiscErr
}
func (f *fakeForumStore) ListParticipatingDiscussions(context.Context, string, string, int) ([]forums.DiscussionSummary, error) {
	return nil, nil
}
func (f *fakeForumStore) MuteDiscussion(context.Context, string, string, string) error { return nil }
func (f *fakeForumStore) UnmuteDiscussion(context.Context, string, string) error       { return nil }
func (f *fakeForumStore) StartDiscussion(context.Context, forums.DiscussionInsert, []byte) error {
	return nil
}
func (f *fakeForumStore) CreateDiscussionShell(_ context.Context, _, _, _, _, _, _, _ string, _ inbound.Origin) error {
	return nil
}
func (f *fakeForumStore) LoadDiscussionForPost(context.Context, string, string) (forums.DiscussionPostContext, error) {
	return forums.DiscussionPostContext{}, nil
}
func (f *fakeForumStore) ListMessages(context.Context, string, string, string, int) ([]forums.MessageView, bool, error) {
	return nil, false, nil
}
func (f *fakeForumStore) LivePollSeconds(context.Context, string) (int, error) { return 5, nil }
func (f *fakeForumStore) PostMessage(context.Context, forums.MessageInsert, []byte) error {
	return nil
}
func (f *fakeForumStore) ListForumAgents(context.Context, string) ([]forums.ForumAgentMember, error) {
	return nil, nil
}
func (f *fakeForumStore) LookupAgentsByName(context.Context, string, []string) ([]forums.ForumAgentMember, error) {
	return nil, nil
}
func (f *fakeForumStore) NotifyTargets(context.Context, string, string, string) ([]string, error) {
	return nil, nil
}
func (f *fakeForumStore) MentionedPartnerIDs(context.Context, string, []string, string) ([]string, []string, error) {
	return nil, nil, nil
}
func (f *fakeForumStore) AddDiscussionParticipants(context.Context, string, string, []string, string) error {
	return nil
}
func (f *fakeForumStore) IsDiscussionParticipant(context.Context, string, string, string) (bool, error) {
	return false, nil
}
func (f *fakeForumStore) SlackTarget(context.Context, string) (string, string, error) {
	return "", "", nil
}
func (f *fakeForumStore) SetDiscussionSlackThreadTS(context.Context, string, string) error {
	return nil
}
func (f *fakeForumStore) SetDiscussionStatus(context.Context, string, string) error { return nil }
func (f *fakeForumStore) MOTDTargets(context.Context, string) ([]forums.MotdTarget, error) {
	return nil, nil
}

// fakeTicketStore satisfies tickets.Store — duplicated from package main's
// tickets_wrapper_test.go (this package can't import package main; that copy
// is now removed since bindings was its only consumer, ADR-0179 slice 9).
type fakeTicketStore struct {
	ticket        tickets.TicketSummary
	getErr        error
	lifecycle     string
	lifecycleErr  error
	promoteErr    error
	promoteCalled bool
	agentOwners   map[string]string
}

var _ tickets.Store = (*fakeTicketStore)(nil)

func (f *fakeTicketStore) ListProjects(context.Context, string) ([]tickets.TicketProjectSummary, error) {
	return nil, nil
}
func (f *fakeTicketStore) CreateTicket(context.Context, tickets.TicketInsert, []byte) error {
	return nil
}
func (f *fakeTicketStore) GetTicket(context.Context, string, string) (tickets.TicketSummary, error) {
	return f.ticket, f.getErr
}
func (f *fakeTicketStore) ListTickets(context.Context, string, tickets.TicketFilter, int, int) ([]tickets.TicketSummary, error) {
	return nil, nil
}
func (f *fakeTicketStore) UpdateTicket(context.Context, string, string, tickets.TicketUpdate, string, []byte) error {
	return nil
}
func (f *fakeTicketStore) GetTicketLifecycle(context.Context, string, string) (string, error) {
	return f.lifecycle, f.lifecycleErr
}
func (f *fakeTicketStore) PromoteTicket(context.Context, string, string, string, []byte) error {
	f.promoteCalled = true
	return f.promoteErr
}
func (f *fakeTicketStore) AddComment(context.Context, tickets.CommentInsert, []byte) error {
	return nil
}
func (f *fakeTicketStore) ListComments(context.Context, string) ([]tickets.TicketCommentView, error) {
	return nil, nil
}
func (f *fakeTicketStore) CloseTicket(context.Context, string, string, string, string, []byte) error {
	return nil
}
func (f *fakeTicketStore) UpdateCommentByExternalRef(_ context.Context, _ tickets.CommentSelector, _ string) error {
	return nil
}
func (f *fakeTicketStore) TombstoneCommentByExternalRef(_ context.Context, _ tickets.CommentSelector) error {
	return nil
}
func (f *fakeTicketStore) AgentOwner(_ context.Context, _, agentID string) (string, bool, error) {
	owner, ok := f.agentOwners[agentID]
	return owner, ok, nil
}

// fakeIntegrationStore satisfies integrations.Store — duplicated from package
// main's partner_integration_fake_test.go (this package can't import package
// main).
type fakeIntegrationStore struct {
	ownerScope   string
	ownerKind    string // defaults to slack
	ownerPartner string
	ownerFound   bool
	ownerErr     error

	credsResult map[string]string
	credsErr    error
}

var _ integrations.Store = (*fakeIntegrationStore)(nil)

func (f *fakeIntegrationStore) CreatePartnerIntegration(context.Context, integrations.CreatePartnerIntegrationParams) (string, error) {
	return "", nil
}
func (f *fakeIntegrationStore) ListPartnerIntegrations(context.Context, string, string) ([]integrations.PartnerIntegrationSummary, error) {
	return nil, nil
}
func (f *fakeIntegrationStore) ListCollectiveIntegrations(context.Context, string) ([]integrations.PartnerIntegrationSummary, error) {
	return nil, nil
}
func (f *fakeIntegrationStore) GetPartnerIntegrationCreds(_ context.Context, _ string) (map[string]string, error) {
	return f.credsResult, f.credsErr
}
func (f *fakeIntegrationStore) ListCredentialsForKindSpine(context.Context, string, string, string) ([]integrations.IntegrationCreds, error) {
	return nil, nil
}
func (f *fakeIntegrationStore) DeleteIntegration(context.Context, string, string) error { return nil }
func (f *fakeIntegrationStore) UpdateIntegration(context.Context, string, string, string, map[string]string, map[string]any, []string) error {
	return nil
}
func (f *fakeIntegrationStore) IntegrationHead(context.Context, string, string) (integrations.IntegrationHead, bool, error) {
	scope := f.ownerScope
	if scope == "" {
		scope = integrations.OwnerScopePartner
	}
	kind := f.ownerKind
	if kind == "" {
		kind = "slack"
	}
	return integrations.IntegrationHead{OwnerScope: scope, Kind: kind, PartnerID: f.ownerPartner}, f.ownerFound, f.ownerErr
}
func (f *fakeIntegrationStore) GetNotificationSenderCreds(context.Context, string) (map[string]string, bool, error) {
	return nil, false, nil
}
func (f *fakeIntegrationStore) SetNotificationSender(context.Context, string, string) error {
	return nil
}
func (f *fakeIntegrationStore) ListCalendarIntegrationsForPolling(context.Context) ([]integrations.CalendarIntegrationRow, error) {
	return nil, nil
}
func (f *fakeIntegrationStore) RecordPollResult(context.Context, string, bool) error { return nil }
func (f *fakeIntegrationStore) HasLiveCalendarIntegration(context.Context, string, string) (bool, error) {
	return false, nil
}

// fakeEchoStore satisfies echo.Store — duplicated from package main's
// echo_store_test.go (this package can't import package main).
type fakeEchoStore struct {
	recorded  []struct{ collectiveID, adapterType, externalRef, spineID string }
	recordErr error
}

func (f *fakeEchoStore) RecordOutbound(_ context.Context, collectiveID, adapterType, externalRef, spineID string) error {
	f.recorded = append(f.recorded, struct{ collectiveID, adapterType, externalRef, spineID string }{
		collectiveID, adapterType, externalRef, spineID,
	})
	return f.recordErr
}
func (f *fakeEchoStore) IsOutboundEcho(context.Context, string, string, string) (bool, error) {
	return false, nil
}

// bindingServer builds a Deps wired for the handler unit tests: a happy
// collective resolver, permissive perms, a forums fake pre-seeded with the
// discussion the deleted-discussion-scope lookups need, and a tickets fake
// whose one ticket is authored by vCaller (so the task-binding write gate
// admits it by default).
//
// Perms is shared by pointer across Deps, TicketAuthz, and IntegrationAuthz —
// production's bindingsDeps() (package main) rebuilds TicketAuthz/
// IntegrationAuthz fresh from s.perms on every request, so a test that swaps
// d.Perms must use setPerms (below) rather than field assignment, or the
// authz sub-Deps would keep answering off the original fake.
func bindingServer(fb *fakeBindingStore) *Deps {
	perms := &fakePerms{allow: true}
	ticketsDeps := &tickets.Deps{
		Store:  &fakeTicketStore{ticket: tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller}},
		Perms:  perms,
		Logger: discardLogger(),
	}
	integrationsDeps := &integrations.Deps{
		Store:  &fakeIntegrationStore{ownerPartner: vCaller, ownerFound: true},
		Perms:  perms,
		Logger: discardLogger(),
	}
	return &Deps{
		Store:            fb,
		Logger:           discardLogger(),
		Collectives:      happyResolver(),
		Perms:            perms,
		Forums:           &fakeForumStore{getDisc: forums.DiscussionSummary{ForumID: vUUID}},
		Tickets:          ticketsDeps.Store,
		TicketAuthz:      ticketsDeps,
		Integrations:     integrationsDeps.Store,
		IntegrationAuthz: integrationsDeps,
	}
}

// setPerms swaps the perms fake on d AND on its TicketAuthz/IntegrationAuthz
// sub-Deps, mirroring production's bindingsDeps() (package main), which
// rebuilds every sub-Deps fresh off the single s.perms field each request.
func (d *Deps) setPerms(p perms.Checker) {
	d.Perms = p
	if d.TicketAuthz != nil {
		d.TicketAuthz.Perms = p
	}
	if d.IntegrationAuthz != nil {
		d.IntegrationAuthz.Perms = p
	}
}
