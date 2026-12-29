package spinewriters

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/eyelock/collective/domain/contract"
	disc "github.com/eyelock/collective/domain/discussion"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

var collectiveVia = inbound.Via{IntegrationID: "coll-1", CollectiveOwned: true}

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// fakeInboundResolver is a local, narrow fake for InboundResolver — the
// scaffolding-duplication pattern every prior Tier 1/2 slice's test uses
// instead of importing package main's test fakes.
type fakeInboundResolver struct {
	partnerID            string
	discussionID         string
	forumID              string
	forumIntegrationID   *string
	forumErr             error
	ticketID             string
	lastForumExternalRef string
	// taskByAdapter, when set, answers task binding lookups per adapter type.
	taskByAdapter  map[string]string
	partnerAdapter string
	partnerVia     inbound.Via
}

func (f *fakeInboundResolver) ResolvePartnerByChannel(_ context.Context, _, adapter, _ string, via inbound.Via) (string, error) {
	f.partnerAdapter = adapter
	f.partnerVia = via
	return f.partnerID, nil
}
func (f *fakeInboundResolver) ResolveExternalAuthors(_ context.Context, _ string, refs []inbound.ExternalAuthorRef) (map[inbound.ExternalAuthorRef]inbound.ResolvedAuthor, error) {
	return nil, nil
}
func (f *fakeInboundResolver) ResolveDiscussionBindingByExternalRef(_ context.Context, _, _, _ string, _ inbound.Via) (string, error) {
	return f.discussionID, nil
}
func (f *fakeInboundResolver) ResolveForumBindingByExternalRef(_ context.Context, _, _, externalRef string, _ inbound.Via) (string, *string, error) {
	f.lastForumExternalRef = externalRef
	return f.forumID, f.forumIntegrationID, f.forumErr
}
func (f *fakeInboundResolver) ResolveTaskBindingByExternalRef(_ context.Context, _, adapter, _ string, _ inbound.Via) (string, error) {
	if f.taskByAdapter != nil {
		return f.taskByAdapter[adapter], nil
	}
	return f.ticketID, nil
}

// fakeForumsWriter is a local, narrow fake for ForumsWriter.
type fakeForumsWriter struct {
	loadForumID string
	loadErr     error

	notifyRecipients []string
	notifyErr        error

	mentionedNotify  []string
	mentionedDrawIns []string

	posted         []MessageInsert
	postedPayloads [][]byte
	postErr        error

	addParticipantsCalls int
	addParticipantsErr   error

	getForumCreatedBy string
	getForumErr       error

	shells                        int
	shellDiscussionID             string
	shellTopic                    string
	shellStartedBy                string
	shellStartedByExternal        string
	shellStartedByExternalAdapter string
	shellOrigin                   inbound.Origin
	createShellErr                error

	setStatusDiscussionID string
	setStatusStatus       string
}

func (f *fakeForumsWriter) LoadDiscussionForPost(_ context.Context, _, _ string) (string, error) {
	return f.loadForumID, f.loadErr
}
func (f *fakeForumsWriter) NotifyTargets(_ context.Context, _, _, _ string) ([]string, error) {
	return f.notifyRecipients, f.notifyErr
}
func (f *fakeForumsWriter) MentionedPartnerIDs(_ context.Context, _ string, _ []string, _ string) ([]string, []string, error) {
	return f.mentionedNotify, f.mentionedDrawIns, nil
}
func (f *fakeForumsWriter) PostMessage(_ context.Context, m MessageInsert, payloadJSON []byte) error {
	f.posted = append(f.posted, m)
	f.postedPayloads = append(f.postedPayloads, payloadJSON)
	return f.postErr
}
func (f *fakeForumsWriter) AddDiscussionParticipants(_ context.Context, _, _ string, _ []string, _ string) error {
	f.addParticipantsCalls++
	return f.addParticipantsErr
}
func (f *fakeForumsWriter) GetForum(_ context.Context, _, _ string) (string, error) {
	return f.getForumCreatedBy, f.getForumErr
}
func (f *fakeForumsWriter) CreateDiscussionShell(_ context.Context, _, _, discussionID, topic, startedBy, startedByExternal, startedByExternalAdapter string, origin inbound.Origin) error {
	f.shellOrigin = origin
	f.shells++
	f.shellDiscussionID = discussionID
	f.shellTopic = topic
	f.shellStartedBy = startedBy
	f.shellStartedByExternal = startedByExternal
	f.shellStartedByExternalAdapter = startedByExternalAdapter
	return f.createShellErr
}
func (f *fakeForumsWriter) SetDiscussionStatus(_ context.Context, discussionID, status string) error {
	f.setStatusDiscussionID = discussionID
	f.setStatusStatus = status
	return nil
}

// fakeBindingsWriter is a local, narrow fake for BindingsWriter.
type fakeBindingsWriter struct {
	createID  string
	createErr error

	calls           int
	lastScopeType   string
	lastExternalRef string
	lastIsPrimary   bool
}

func (f *fakeBindingsWriter) CreateDiscussionBinding(_ context.Context, _, scopeType, _, _, externalRef string, isPrimary bool, _, _ *string, _ bool) (string, error) {
	f.calls++
	f.lastScopeType = scopeType
	f.lastExternalRef = externalRef
	f.lastIsPrimary = isPrimary
	return f.createID, f.createErr
}

// fakeEchoStore is a local, narrow fake for echo.Store.
type fakeEchoStore struct {
	isEcho   bool
	echoErr  error
	recorded int
}

func (f *fakeEchoStore) RecordOutbound(_ context.Context, _, _, _, _ string) error {
	f.recorded++
	return nil
}
func (f *fakeEchoStore) IsOutboundEcho(_ context.Context, _, _, _ string) (bool, error) {
	return f.isEcho, f.echoErr
}

func newDiscussionWriter(deps Deps, collectiveID, channelType string) *DiscussionWriter {
	if deps.Logger == nil {
		deps.Logger = discardLogger()
	}
	return &DiscussionWriter{Deps: deps, CollectiveID: collectiveID, ChannelType: channelType, Via: collectiveVia}
}

// fakeTicketsWriter tracks AddComment/UpdateComment/Tombstone/UpdateTicket calls.
type fakeTicketsWriter struct {
	addedComment  *CommentInsert
	updatedRef    string
	updatedBody   string
	tombstonedRef string
	updatedStatus *string
	selector      CommentSelector
}

func (f *fakeTicketsWriter) AddComment(_ context.Context, c CommentInsert, _ []byte) error {
	f.addedComment = &c
	return nil
}
func (f *fakeTicketsWriter) UpdateCommentByExternalRef(_ context.Context, sel CommentSelector, body string) error {
	ref := sel.ExternalRef
	f.selector = sel
	f.updatedRef = ref
	f.updatedBody = body
	return nil
}
func (f *fakeTicketsWriter) TombstoneCommentByExternalRef(_ context.Context, sel CommentSelector) error {
	ref := sel.ExternalRef
	f.selector = sel
	f.tombstonedRef = ref
	return nil
}
func (f *fakeTicketsWriter) UpdateTicket(_ context.Context, _, _ string, status *string, _ string, _ []byte) error {
	f.updatedStatus = status
	return nil
}

func newTaskWriter(ts *fakeTicketsWriter, resolver *fakeInboundResolver) *TaskWriter {
	return &TaskWriter{
		Deps: Deps{
			Logger:          discardLogger(),
			Tickets:         ts,
			InboundResolver: resolver,
		},
		CollectiveID: "c-uuid",
		Adapter:      "github-issues",
		Via:          collectiveVia,
	}
}

func TestTaskWriter_AppendTaskStub_CommentWithExternalRef(t *testing.T) {
	ts := &fakeTicketsWriter{}
	resolver := &fakeInboundResolver{ticketID: "t1"}
	w := newTaskWriter(ts, resolver)

	stub := task.TaskStub{
		ExternalRef: contract.ExternalRef{
			Adapter:    "github-issues",
			ThreadRef:  "acme/platform/7",
			MessageRef: "comment:99",
		},
		AuthorExternal: "alice",
		Body:           "lgtm",
	}
	if err := w.AppendTaskStub(context.Background(), stub); err != nil {
		t.Fatalf("AppendTaskStub() = %v", err)
	}
	if ts.addedComment == nil {
		t.Fatal("AddComment was not called")
	}
	if ts.addedComment.ExternalRef != "comment:99" {
		t.Errorf("comment.ExternalRef = %q, want comment:99", ts.addedComment.ExternalRef)
	}
	if ts.addedComment.TicketID != "t1" {
		t.Errorf("comment.TicketID = %q, want t1", ts.addedComment.TicketID)
	}
	// The sender is looked up on the integration that delivered the comment.
	if resolver.partnerVia != collectiveVia {
		t.Errorf("sender looked up via %+v, want %+v", resolver.partnerVia, collectiveVia)
	}
}

func TestTaskWriter_AppendTaskStub_NoBinding_Skips(t *testing.T) {
	ts := &fakeTicketsWriter{}
	resolver := &fakeInboundResolver{} // returns ""
	w := newTaskWriter(ts, resolver)
	stub := task.TaskStub{
		ExternalRef: contract.ExternalRef{ThreadRef: "unbound", MessageRef: "comment:1"},
	}
	if err := w.AppendTaskStub(context.Background(), stub); err != nil {
		t.Fatalf("AppendTaskStub() = %v", err)
	}
	if ts.addedComment != nil {
		t.Error("AddComment should not be called when no binding matches")
	}
}

func TestTaskWriter_AmendTaskStub_CommentEdit(t *testing.T) {
	ts := &fakeTicketsWriter{}
	w := newTaskWriter(ts, &fakeInboundResolver{ticketID: "t1"})

	newBody := "edited body"
	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "comment:99"}
	if err := w.AmendTaskStub(context.Background(), ref, task.UpdateTaskRequest{
		ExternalRef: ref,
		Body:        &newBody,
	}); err != nil {
		t.Fatalf("AmendTaskStub() = %v", err)
	}
	if ts.updatedRef != "comment:99" || ts.updatedBody != "edited body" {
		t.Errorf("UpdateCommentByExternalRef called with ref=%q body=%q", ts.updatedRef, ts.updatedBody)
	}
}

func TestTaskWriter_AmendTaskStub_IssueStatus(t *testing.T) {
	ts := &fakeTicketsWriter{}
	resolver := &fakeInboundResolver{ticketID: "t1"}
	w := newTaskWriter(ts, resolver)

	// Inbound carries the adapter-normalised vocab ("closed"); the spine maps it
	// to the new Tasks vocab ("done") before writing (ADR-0072 §3).
	status := "closed"
	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "7"}
	if err := w.AmendTaskStub(context.Background(), ref, task.UpdateTaskRequest{
		ExternalRef: ref,
		Status:      &status,
	}); err != nil {
		t.Fatalf("AmendTaskStub() = %v", err)
	}
	if ts.updatedStatus == nil || *ts.updatedStatus != "done" {
		t.Errorf("UpdateTicket called with status=%v, want done", ts.updatedStatus)
	}
}

func TestTaskWriter_AmendTaskStub_IssueWithoutStatus_Noop(t *testing.T) {
	ts := &fakeTicketsWriter{}
	resolver := &fakeInboundResolver{ticketID: "t1"}
	w := newTaskWriter(ts, resolver)

	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "7"}
	body := "new body"
	if err := w.AmendTaskStub(context.Background(), ref, task.UpdateTaskRequest{
		ExternalRef: ref,
		Body:        &body,
	}); err != nil {
		t.Fatalf("AmendTaskStub() = %v", err)
	}
	if ts.updatedStatus != nil {
		t.Error("UpdateTicket should not be called for issue body-only edits (deferred)")
	}
}

func TestTaskWriter_CloseTaskStub_CommentDelete(t *testing.T) {
	ts := &fakeTicketsWriter{}
	w := newTaskWriter(ts, &fakeInboundResolver{ticketID: "t1"})

	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "comment:99"}
	if err := w.CloseTaskStub(context.Background(), ref, contract.PartnerRef{}); err != nil {
		t.Fatalf("CloseTaskStub() = %v", err)
	}
	if ts.tombstonedRef != "comment:99" {
		t.Errorf("TombstoneCommentByExternalRef called with ref=%q, want comment:99", ts.tombstonedRef)
	}
}

func TestTaskWriter_CloseTaskStub_NonComment_Noop(t *testing.T) {
	ts := &fakeTicketsWriter{}
	w := newTaskWriter(ts, &fakeInboundResolver{ticketID: "t1"})
	// MessageRef is a plain issue number, not a comment ref.
	ref := contract.ExternalRef{ThreadRef: "acme/platform/7", MessageRef: "7"}
	if err := w.CloseTaskStub(context.Background(), ref, contract.PartnerRef{}); err != nil {
		t.Fatalf("CloseTaskStub() = %v", err)
	}
	if ts.tombstonedRef != "" {
		t.Error("Tombstone should not be called for non-comment refs")
	}
}

func TestIsCommentRef(t *testing.T) {
	if !isCommentRef("comment:99") {
		t.Error("comment:99 should be a comment ref")
	}
	if isCommentRef("7") {
		t.Error("7 should not be a comment ref")
	}
	if isCommentRef("comment:") {
		t.Error("comment: alone should not be a comment ref")
	}
	if isCommentRef("") {
		t.Error("empty should not be a comment ref")
	}
}

func TestParseMentions(t *testing.T) {
	got := parseMentions("hey @Alice and @bob, also @alice again")
	want := []string{"alice", "bob"}
	if len(got) != len(want) {
		t.Fatalf("parseMentions() = %v, want %v", got, want)
	}
	for i, h := range want {
		if got[i] != h {
			t.Errorf("parseMentions()[%d] = %q, want %q", i, got[i], h)
		}
	}
}

func TestNormalisedStatusToSpine(t *testing.T) {
	cases := map[string]string{
		"open":        "todo",
		"in_progress": "in_progress",
		"closed":      "done",
		"unknown":     "todo",
	}
	for in, want := range cases {
		if got := normalisedStatusToSpine(in); got != want {
			t.Errorf("normalisedStatusToSpine(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFirstLine(t *testing.T) {
	if got := firstLine("  hello world  \nsecond line"); got != "hello world" {
		t.Errorf("firstLine() = %q, want %q", got, "hello world")
	}
	if got := firstLine("\n\n"); got != "Thread from channel" {
		t.Errorf("firstLine() = %q, want fallback", got)
	}
}

// --- DiscussionWriter.AppendStub ---

func TestDiscussionWriter_AppendStub_EchoSuppressed(t *testing.T) {
	res := &fakeInboundResolver{discussionID: "d1"}
	echos := &fakeEchoStore{isEcho: true}
	w := newDiscussionWriter(Deps{Echos: echos, InboundResolver: res}, "c1", "github-discussions")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "eyelock/repo/7", MessageRef: "discussion:D_1"},
		Body:        "our own mirrored content",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if res.lastForumExternalRef != "" {
		t.Error("echoed stub must short-circuit before any binding resolution")
	}
}

func TestDiscussionWriter_AppendStub_NoBindingAndNoForum_Drops(t *testing.T) {
	res := &fakeInboundResolver{} // discussionID "" AND forumID "" → bound to nothing
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C9:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "orphan message",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shells != 0 || len(fw.posted) != 0 {
		t.Errorf("shells=%d posted=%d, want 0/0 — unknown channel must drop", fw.shells, len(fw.posted))
	}
}

func TestDiscussionWriter_AppendStub_ExistingBinding_FullSuccess(t *testing.T) {
	res := &fakeInboundResolver{discussionID: "d1", partnerID: "p1"}
	fw := &fakeForumsWriter{
		loadForumID:      "f1",
		notifyRecipients: []string{"subscriber-1"},
	}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1", MessageRef: "2"},
		AuthorExternal: "U1",
		Body:           "hey @Alice",
		Metadata:       &contract.Metadata{Attributes: map[string]string{"k": "v"}},
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if len(fw.posted) != 1 {
		t.Fatalf("posted = %d, want 1", len(fw.posted))
	}
	if fw.posted[0].AuthorPartner != "p1" || fw.posted[0].DiscussionID != "d1" {
		t.Errorf("posted[0] = %+v, want author p1 on discussion d1", fw.posted[0])
	}
	if len(fw.postedPayloads) != 1 || len(fw.postedPayloads[0]) == 0 {
		t.Errorf("postedPayloads = %v, want a non-empty payload", fw.postedPayloads)
	}
	if fw.addParticipantsCalls != 1 {
		t.Errorf("AddDiscussionParticipants called %d times, want 1", fw.addParticipantsCalls)
	}
}

func TestDiscussionWriter_AppendStub_LoadDiscussionForPostError(t *testing.T) {
	wantErr := errors.New("db down")
	res := &fakeInboundResolver{discussionID: "d1"}
	fw := &fakeForumsWriter{loadErr: wantErr}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1", MessageRef: "2"},
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("AppendStub() err = %v, want %v", err, wantErr)
	}
}

func TestDiscussionWriter_AppendStub_NotifyTargetsError(t *testing.T) {
	wantErr := errors.New("notify failed")
	res := &fakeInboundResolver{discussionID: "d1"}
	fw := &fakeForumsWriter{loadForumID: "f1", notifyErr: wantErr}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1", MessageRef: "2"},
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("AppendStub() err = %v, want %v", err, wantErr)
	}
}

func TestDiscussionWriter_AppendStub_PostMessageError(t *testing.T) {
	wantErr := errors.New("insert failed")
	res := &fakeInboundResolver{discussionID: "d1"}
	fw := &fakeForumsWriter{loadForumID: "f1", postErr: wantErr}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1", MessageRef: "2"},
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("AppendStub() err = %v, want %v", err, wantErr)
	}
}

// --- DiscussionWriter.openDiscussionFromInbound (via AppendStub, no existing binding) ---

func TestDiscussionWriter_AppendStub_OpensDiscussion_TopLevelSlack(t *testing.T) {
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{}
	bs := &fakeBindingsWriter{createID: "anchor-1"}
	echos := &fakeEchoStore{}
	w := newDiscussionWriter(Deps{Forums: fw, Bindings: bs, Echos: echos, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		AuthorStatus:   "unmapped",
		Body:           "First line topic\nsecond line ignored",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shells != 1 {
		t.Fatalf("CreateDiscussionShell called %d times, want 1", fw.shells)
	}
	if fw.shellStartedBy != "" || fw.shellStartedByExternal != "U1" || fw.shellStartedByExternalAdapter != "slack" {
		t.Errorf("started_by = %q ext=%q adapter=%q, want external starter preserved",
			fw.shellStartedBy, fw.shellStartedByExternal, fw.shellStartedByExternalAdapter)
	}
	if fw.shellTopic != "First line topic" {
		t.Errorf("topic = %q, want first non-empty line", fw.shellTopic)
	}
	if bs.calls != 1 || bs.lastScopeType != "discussion" || bs.lastExternalRef != "C1:1700000000.000100" || bs.lastIsPrimary {
		t.Errorf("anchor binding = %+v, want one non-primary discussion binding", bs)
	}
}

func TestDiscussionWriter_AppendStub_OpensDiscussion_MappedAuthorAsStarter(t *testing.T) {
	// A mapped author becomes started_by directly; GetForum fallback is not consulted.
	res := &fakeInboundResolver{forumID: "f1", partnerID: "p1"}
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "top level",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shellStartedBy != "p1" || fw.shellStartedByExternal != "" {
		t.Errorf("started_by = %q ext=%q, want mapped partner p1 with no external fallback", fw.shellStartedBy, fw.shellStartedByExternal)
	}
}

func TestDiscussionWriter_AppendStub_OpensDiscussion_NoAuthorFallsBackToForumOwner(t *testing.T) {
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{getForumCreatedBy: "owner-uuid"}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		Body:        "no author at all",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shellStartedBy != "owner-uuid" {
		t.Errorf("started_by = %q, want forum owner fallback owner-uuid", fw.shellStartedBy)
	}
}

func TestDiscussionWriter_AppendStub_OpensDiscussion_GetForumError(t *testing.T) {
	wantErr := errors.New("forum lookup failed")
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{getForumErr: wantErr}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef: contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		Body:        "no author at all",
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("AppendStub() err = %v, want %v", err, wantErr)
	}
}

func TestDiscussionWriter_AppendStub_OpensDiscussion_CreateDiscussionShellError(t *testing.T) {
	wantErr := errors.New("insert failed")
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{createShellErr: wantErr}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "top level",
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("AppendStub() err = %v, want %v", err, wantErr)
	}
}

func TestDiscussionWriter_AppendStub_ResolveForumBindingError(t *testing.T) {
	wantErr := errors.New("resolver down")
	res := &fakeInboundResolver{forumErr: wantErr}
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "top level",
	})
	if !errors.Is(err, wantErr) {
		t.Errorf("AppendStub() err = %v, want %v", err, wantErr)
	}
}

func TestDiscussionWriter_AppendStub_BindingsNil_AnchorSkipped(t *testing.T) {
	// Bindings unset (nil interface) must not panic — anchor materialisation
	// is best-effort and simply skipped.
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "top level",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shells != 1 {
		t.Errorf("shells = %d, want 1 — the discussion still opens without an anchor", fw.shells)
	}
}

func TestDiscussionWriter_AppendStub_AnchorMaterialiseError_BestEffort(t *testing.T) {
	// CreateDiscussionBinding failing must only warn — the message write
	// already succeeded, so AppendStub still returns nil.
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{}
	bs := &fakeBindingsWriter{createErr: errors.New("anchor insert failed")}
	w := newDiscussionWriter(Deps{Forums: fw, Bindings: bs, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000000.000100"},
		AuthorExternal: "U1",
		Body:           "top level",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v, want nil (anchor failure is best-effort)", err)
	}
	if bs.calls != 1 {
		t.Errorf("CreateDiscussionBinding called %d times, want 1", bs.calls)
	}
}

func TestDiscussionWriter_AppendStub_GitHubDiscussions_OpensOnCategoryRef(t *testing.T) {
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "github-discussions")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "acme/platform/5", MessageRef: "discussion:D_kwABC"},
		AuthorExternal: "octocat",
		Body:           "New idea",
		Metadata:       &contract.Metadata{Attributes: map[string]string{"category_ref": "acme/platform#DIC_kwDOABC"}},
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shells != 1 {
		t.Fatalf("shells = %d, want 1", fw.shells)
	}
	if res.lastForumExternalRef != "acme/platform#DIC_kwDOABC" {
		t.Errorf("forum lookup ref = %q, want the category ref", res.lastForumExternalRef)
	}
}

func TestDiscussionWriter_AppendStub_GitHubDiscussions_CommentDoesNotOpen(t *testing.T) {
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "github-discussions")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "github-discussions", ThreadRef: "acme/platform/5", MessageRef: "comment:DC_kwABC"},
		AuthorExternal: "octocat",
		Body:           "a reply into the void",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shells != 0 {
		t.Errorf("shells = %d, want 0 — an untracked comment must not open", fw.shells)
	}
}

func TestDiscussionWriter_AppendStub_ReplyToUntrackedThreadDoesNotOpen(t *testing.T) {
	res := &fakeInboundResolver{forumID: "f1"}
	fw := &fakeForumsWriter{}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res}, "c1", "slack")
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1700000000.000100", MessageRef: "1700000099.000500"},
		AuthorExternal: "U1",
		Body:           "reply into the void",
	})
	if err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if fw.shells != 0 {
		t.Errorf("shells = %d, want 0 — a reply to an untracked thread must drop", fw.shells)
	}
	if res.lastForumExternalRef != "" {
		t.Error("forum binding must not be consulted for a reply")
	}
}

// --- DiscussionWriter: the remaining SpineWriter methods ---

func TestDiscussionWriter_AmendStub_NotYetImplemented(t *testing.T) {
	w := newDiscussionWriter(Deps{}, "c1", "slack")
	if err := w.AmendStub(context.Background(), contract.ExternalRef{}, "new body", time.Now(), nil); err != nil {
		t.Fatalf("AmendStub() err = %v, want nil", err)
	}
}

func TestDiscussionWriter_MarkStubDeleted_NotYetImplemented(t *testing.T) {
	w := newDiscussionWriter(Deps{}, "c1", "slack")
	if err := w.MarkStubDeleted(context.Background(), contract.ExternalRef{}, time.Now(), contract.PartnerRef{}); err != nil {
		t.Fatalf("MarkStubDeleted() err = %v, want nil", err)
	}
}

// A close names the external thread; the discussion bound to it is archived.
func TestDiscussionWriter_ArchiveSpineThread(t *testing.T) {
	for _, tc := range []struct{ name, bound, wantID, wantStatus string }{
		{"bound thread", "d1", "d1", "archived"},
		{"unbound thread", "", "", ""},
	} {
		fw := &fakeForumsWriter{}
		w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: &fakeInboundResolver{discussionID: tc.bound}}, "c1", "github-discussions")
		if err := w.ArchiveSpineThread(context.Background(), "o/r/1", time.Now(), contract.PartnerRef{}); err != nil {
			t.Fatalf("%s: ArchiveSpineThread() err = %v", tc.name, err)
		}
		if fw.setStatusDiscussionID != tc.wantID || fw.setStatusStatus != tc.wantStatus {
			t.Errorf("%s: SetDiscussionStatus(%q, %q), want (%q, %q)", tc.name, fw.setStatusDiscussionID, fw.setStatusStatus, tc.wantID, tc.wantStatus)
		}
	}
}

// A GitHub discussion sender is linked under "github".
func TestDiscussionWriter_AppendStub_MapsGitHubSender(t *testing.T) {
	res := &fakeInboundResolver{partnerID: "p1", discussionID: "d1"}
	fw := &fakeForumsWriter{loadForumID: "f1"}
	w := newDiscussionWriter(Deps{Forums: fw, InboundResolver: res, Logger: discardLogger()}, "c1", "github-discussions")
	if err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{ThreadRef: "o/r/1", MessageRef: "comment:C1"},
		AuthorExternal: "octo",
	}); err != nil {
		t.Fatalf("AppendStub() err = %v", err)
	}
	if res.partnerAdapter != "github" {
		t.Errorf("identity looked up under %q, want github", res.partnerAdapter)
	}
}

// --- TaskWriter: echo suppression on inbound comments ---

func TestTaskWriter_AppendTaskStub_CommentEchoSuppressed(t *testing.T) {
	ts := &fakeTicketsWriter{}
	resolver := &fakeInboundResolver{ticketID: "t1"}
	echos := &fakeEchoStore{isEcho: true}
	w := &TaskWriter{
		Deps: Deps{
			Logger:          discardLogger(),
			Tickets:         ts,
			InboundResolver: resolver,
			Echos:           echos,
		},
		CollectiveID: "c-uuid",
	}
	stub := task.TaskStub{
		ExternalRef: contract.ExternalRef{
			Adapter:    "github-issues",
			ThreadRef:  "acme/platform/7",
			MessageRef: "comment:99",
		},
		AuthorExternal: "alice",
		Body:           "our own mirrored comment",
	}
	if err := w.AppendTaskStub(context.Background(), stub); err != nil {
		t.Fatalf("AppendTaskStub() = %v", err)
	}
	if ts.addedComment != nil {
		t.Error("AddComment should not be called when the comment is our own echo")
	}
}

func TestTaskWriter_AppendTaskStub_CommentNotEcho_StillAdds(t *testing.T) {
	ts := &fakeTicketsWriter{}
	resolver := &fakeInboundResolver{ticketID: "t1"}
	echos := &fakeEchoStore{isEcho: false}
	w := &TaskWriter{
		Deps: Deps{
			Logger:          discardLogger(),
			Tickets:         ts,
			InboundResolver: resolver,
			Echos:           echos,
		},
		CollectiveID: "c-uuid",
	}
	stub := task.TaskStub{
		ExternalRef: contract.ExternalRef{
			Adapter:    "github-issues",
			ThreadRef:  "acme/platform/7",
			MessageRef: "comment:1",
		},
		AuthorExternal: "bob",
		Body:           "a genuinely new comment",
	}
	if err := w.AppendTaskStub(context.Background(), stub); err != nil {
		t.Fatalf("AppendTaskStub() = %v", err)
	}
	if ts.addedComment == nil {
		t.Error("AddComment should be called when Echos reports no match")
	}
}

// --- unexported payload/preview helpers ---

func TestPreview_Truncates(t *testing.T) {
	long := ""
	for i := 0; i < 250; i++ {
		long += "x"
	}
	got := preview(long)
	if len(got) != 200 {
		t.Errorf("preview() len = %d, want 200", len(got))
	}
}

func TestPreview_ShortBodyUnchanged(t *testing.T) {
	if got := preview("  hi  "); got != "hi" {
		t.Errorf("preview() = %q, want %q", got, "hi")
	}
}

func TestBuildMessageEventPayload_MentionOverridesMessageType(t *testing.T) {
	payload := buildMessageEventPayload("ob1", "c1", "d1", "m1", "body", []string{"p1"}, []string{"p1"})
	if len(payload) == 0 {
		t.Fatal("buildMessageEventPayload() returned empty payload")
	}
	want := []string{`"outbox_id":"ob1"`, `"collective_id":"c1"`, `"discussion_id":"d1"`, `"message_id":"m1"`, `"type":"mention"`}
	for _, sub := range want {
		if !strings.Contains(string(payload), sub) {
			t.Errorf("payload missing %q: %s", sub, payload)
		}
	}
}

// --- the delivery's own adapter ---

func TestTaskWriter_JIRA_CommentStoredOnJIRABoundTicket(t *testing.T) {
	ts := &fakeTicketsWriter{}
	res := &fakeInboundResolver{taskByAdapter: map[string]string{"jira": "t-jira"}, partnerID: "p1"}
	w := newTaskWriter(ts, res)
	w.Adapter = "jira"
	err := w.AppendTaskStub(context.Background(), task.TaskStub{
		ExternalRef:    contract.ExternalRef{Adapter: "jira", ThreadRef: "PROJ-1", MessageRef: "10001"},
		AuthorExternal: "acct-1",
		Body:           "lgtm",
	})
	if err != nil {
		t.Fatalf("AppendTaskStub() = %v", err)
	}
	if ts.addedComment == nil || ts.addedComment.TicketID != "t-jira" {
		t.Fatalf("addedComment = %+v, want a comment on t-jira", ts.addedComment)
	}
	if res.partnerAdapter != "jira" {
		t.Errorf("identity adapter = %q, want jira", res.partnerAdapter)
	}
}

func TestTaskWriter_JIRA_EchoKeyMatchesOutboundMirror(t *testing.T) {
	ts := &fakeTicketsWriter{}
	echos := &fakeEchoStore{isEcho: true}
	w := newTaskWriter(ts, &fakeInboundResolver{ticketID: "t1"})
	w.Adapter, w.Echos = "jira", echos
	err := w.AppendTaskStub(context.Background(), task.TaskStub{
		ExternalRef: contract.ExternalRef{Adapter: "jira", ThreadRef: "PROJ-1", MessageRef: "10001"},
	})
	if err != nil {
		t.Fatalf("AppendTaskStub() = %v", err)
	}
	if ts.addedComment != nil {
		t.Errorf("echoed comment was stored: %+v", ts.addedComment)
	}
}

func TestTaskWriter_JIRA_NeverTouchesGitHubBoundTicket(t *testing.T) {
	ts := &fakeTicketsWriter{}
	res := &fakeInboundResolver{taskByAdapter: map[string]string{"github-issues": "t-gh"}}
	w := newTaskWriter(ts, res)
	w.Adapter = "jira"
	ctx := context.Background()
	body, status := "rewritten", "closed"
	for _, msg := range []string{"comment:99", "acme/platform/7"} {
		ref := contract.ExternalRef{Adapter: "jira", ThreadRef: "acme/platform/7", MessageRef: msg}
		_ = w.AppendTaskStub(ctx, task.TaskStub{ExternalRef: ref, Body: body})
		_ = w.AmendTaskStub(ctx, ref, task.UpdateTaskRequest{ExternalRef: ref, Body: &body, Status: &status})
		_ = w.CloseTaskStub(ctx, ref, contract.PartnerRef{})
	}
	if ts.addedComment != nil || ts.updatedRef != "" || ts.tombstonedRef != "" || ts.updatedStatus != nil {
		t.Errorf("GitHub-bound ticket touched: %+v", ts)
	}
}

// --- personal integrations ----------------------------------------------------

var samVia = inbound.Via{IntegrationID: "pi-sam", OwnerPartnerID: "p-sam"}

func TestTaskWriter_PersonalMapsOnlyItsOwner(t *testing.T) {
	for _, tc := range []struct{ resolved, want string }{{"p-kai", ""}, {"p-sam", "p-sam"}} {
		ts := &fakeTicketsWriter{}
		w := newTaskWriter(ts, &fakeInboundResolver{ticketID: "t1", partnerID: tc.resolved})
		w.Via = samVia
		err := w.AppendTaskStub(context.Background(), task.TaskStub{
			ExternalRef:    contract.ExternalRef{ThreadRef: "a/b/1", MessageRef: "comment:1"},
			AuthorExternal: "login",
		})
		if err != nil || ts.addedComment == nil {
			t.Fatalf("AppendTaskStub() = %v, comment %v", err, ts.addedComment)
		}
		c := ts.addedComment
		if c.AuthorPartner != tc.want || c.AuthorExternal != "login" {
			t.Errorf("author = %q/%q, want %q/login", c.AuthorPartner, c.AuthorExternal, tc.want)
		}
		if c.Origin != samVia.Origin() || c.InboundAdapter != "github-issues" {
			t.Errorf("record = %+v/%q, want the personal integration and github-issues", c.Origin, c.InboundAdapter)
		}
	}
}

func TestTaskWriter_CommentChangesAreScopedToTheDelivery(t *testing.T) {
	ts := &fakeTicketsWriter{}
	w := newTaskWriter(ts, &fakeInboundResolver{ticketID: "t1"})
	w.Via = samVia
	ref := contract.ExternalRef{ThreadRef: "a/b/1", MessageRef: "comment:1"}
	want := CommentSelector{CollectiveID: "c-uuid", TicketID: "t1", ExternalRef: "comment:1",
		Adapter: "github-issues", Personal: true, IntegrationID: "pi-sam"}
	body := "edited"
	_ = w.AmendTaskStub(context.Background(), ref, task.UpdateTaskRequest{ExternalRef: ref, Body: &body})
	if ts.selector != want {
		t.Errorf("edit selector = %+v, want %+v", ts.selector, want)
	}
	ts.selector = CommentSelector{}
	_ = w.CloseTaskStub(context.Background(), ref, contract.PartnerRef{})
	if ts.selector != want {
		t.Errorf("delete selector = %+v, want %+v", ts.selector, want)
	}
}

func TestDiscussionWriter_PersonalNeverShowsAnotherMember(t *testing.T) {
	forums := &fakeForumsWriter{loadForumID: "f1"}
	w := &DiscussionWriter{
		Deps: Deps{
			Logger:          discardLogger(),
			Forums:          forums,
			InboundResolver: &fakeInboundResolver{forumID: "f1", partnerID: "p-kai"},
		},
		CollectiveID: "c-uuid",
		ChannelType:  "slack",
		Via:          samVia,
	}
	err := w.AppendStub(context.Background(), disc.SpineStub{
		ExternalRef:    contract.ExternalRef{Adapter: "slack", ThreadRef: "C1:1.0", MessageRef: "1.0"},
		AuthorExternal: "UKAI",
		Body:           "hi",
	})
	if err != nil || len(forums.posted) != 1 {
		t.Fatalf("AppendStub() = %v, posted %d", err, len(forums.posted))
	}
	if forums.shellStartedBy != "" || forums.shellStartedByExternal != "UKAI" || forums.shellOrigin != samVia.Origin() {
		t.Errorf("shell = by %q external %q origin %+v", forums.shellStartedBy, forums.shellStartedByExternal, forums.shellOrigin)
	}
	if m := forums.posted[0]; m.AuthorPartner != "" || m.Origin != samVia.Origin() {
		t.Errorf("message = author %q origin %+v", m.AuthorPartner, m.Origin)
	}
}
