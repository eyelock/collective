// spine_writers_tickets_adapter_test.go — direct unit tests for
// spineWritersTicketsAdapter, the thin composition-root glue between
// internal/spinewriters.TicketsWriter and package main's ticketStore
// (tickets.Store). Each method just reshapes types and forwards, so these
// tests exercise that reshaping with a fake ticketStore double, mirroring
// spine_writers_forums_adapter_test.go's shape.
package main

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/spinewriters"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// fakeTicketStore is a minimal, package-main-side fake implementing the full
// ticketStore (tickets.Store) interface — only AddComment/
// UpdateCommentByExternalRef/TombstoneCommentByExternalRef/UpdateTicket are
// exercised through spineWritersTicketsAdapter; the rest are no-ops so the
// interface is satisfied.
type fakeTicketStore struct {
	addedComment  *tickets.CommentInsert
	addCommentErr error
	updatedRef    string
	updatedBody   string
	updateCommErr error
	tombstonedRef string
	tombstoneErr  error
	updatedFields *tickets.TicketUpdate
	updatedTicket string
	updateErr     error
}

var _ ticketStore = (*fakeTicketStore)(nil)

func (f *fakeTicketStore) ListProjects(context.Context, string) ([]tickets.TicketProjectSummary, error) {
	return nil, nil
}
func (f *fakeTicketStore) CreateTicket(context.Context, tickets.TicketInsert, []byte) error {
	return nil
}
func (f *fakeTicketStore) GetTicket(context.Context, string, string) (tickets.TicketSummary, error) {
	return tickets.TicketSummary{}, nil
}
func (f *fakeTicketStore) ListTickets(context.Context, string, tickets.TicketFilter, int, int) ([]tickets.TicketSummary, error) {
	return nil, nil
}
func (f *fakeTicketStore) UpdateTicket(_ context.Context, _, ticketID string, fields tickets.TicketUpdate, _ string, _ []byte) error {
	f.updatedTicket = ticketID
	f.updatedFields = &fields
	return f.updateErr
}
func (f *fakeTicketStore) GetTicketLifecycle(context.Context, string, string) (string, error) {
	return "", nil
}
func (f *fakeTicketStore) PromoteTicket(context.Context, string, string, string, []byte) error {
	return nil
}
func (f *fakeTicketStore) AddComment(_ context.Context, c tickets.CommentInsert, _ []byte) error {
	f.addedComment = &c
	return f.addCommentErr
}
func (f *fakeTicketStore) ListComments(context.Context, string) ([]tickets.TicketCommentView, error) {
	return nil, nil
}
func (f *fakeTicketStore) UpdateCommentByExternalRef(_ context.Context, sel tickets.CommentSelector, body string) error {
	ref := sel.ExternalRef
	f.updatedRef = ref
	f.updatedBody = body
	return f.updateCommErr
}
func (f *fakeTicketStore) TombstoneCommentByExternalRef(_ context.Context, sel tickets.CommentSelector) error {
	ref := sel.ExternalRef
	f.tombstonedRef = ref
	return f.tombstoneErr
}
func (f *fakeTicketStore) CloseTicket(context.Context, string, string, string, string, []byte) error {
	return nil
}
func (f *fakeTicketStore) AgentOwner(context.Context, string, string) (string, bool, error) {
	return "", false, nil
}

func TestSpineWritersTicketsAdapter_AddComment(t *testing.T) {
	fs := &fakeTicketStore{}
	a := spineWritersTicketsAdapter{store: fs}
	err := a.AddComment(context.Background(), spinewriters.CommentInsert{
		CommentID:      "cm1",
		TicketID:       "t1",
		CollectiveID:   "c1",
		AuthorPartner:  "p1",
		AuthorExternal: "ext1",
		Body:           "hello",
		OutboxID:       "ob1",
		ExternalRef:    "comment:1",
	}, []byte(`{}`))
	if err != nil {
		t.Fatalf("AddComment() err = %v", err)
	}
	if fs.addedComment == nil {
		t.Fatal("AddComment was not forwarded to the store")
	}
	if fs.addedComment.CommentID != "cm1" || fs.addedComment.TicketID != "t1" ||
		fs.addedComment.ExternalRef != "comment:1" {
		t.Errorf("comment forwarded incorrectly: %+v", fs.addedComment)
	}
}

func TestSpineWritersTicketsAdapter_AddComment_Error(t *testing.T) {
	wantErr := errors.New("boom")
	fs := &fakeTicketStore{addCommentErr: wantErr}
	a := spineWritersTicketsAdapter{store: fs}
	if err := a.AddComment(context.Background(), spinewriters.CommentInsert{}, nil); !errors.Is(err, wantErr) {
		t.Errorf("AddComment() err = %v, want %v", err, wantErr)
	}
}

func TestSpineWritersTicketsAdapter_UpdateCommentByExternalRef(t *testing.T) {
	fs := &fakeTicketStore{}
	a := spineWritersTicketsAdapter{store: fs}
	if err := a.UpdateCommentByExternalRef(context.Background(), spinewriters.CommentSelector{CollectiveID: "c1", TicketID: "t1", ExternalRef: "comment:99"}, "edited"); err != nil {
		t.Fatalf("UpdateCommentByExternalRef() err = %v", err)
	}
	if fs.updatedRef != "comment:99" || fs.updatedBody != "edited" {
		t.Errorf("forwarded ref=%q body=%q, want comment:99/edited", fs.updatedRef, fs.updatedBody)
	}
}

func TestSpineWritersTicketsAdapter_TombstoneCommentByExternalRef(t *testing.T) {
	fs := &fakeTicketStore{}
	a := spineWritersTicketsAdapter{store: fs}
	if err := a.TombstoneCommentByExternalRef(context.Background(), spinewriters.CommentSelector{CollectiveID: "c1", TicketID: "t1", ExternalRef: "comment:5"}); err != nil {
		t.Fatalf("TombstoneCommentByExternalRef() err = %v", err)
	}
	if fs.tombstonedRef != "comment:5" {
		t.Errorf("tombstonedRef = %q, want comment:5", fs.tombstonedRef)
	}
}

func TestSpineWritersTicketsAdapter_UpdateTicket(t *testing.T) {
	fs := &fakeTicketStore{}
	a := spineWritersTicketsAdapter{store: fs}
	status := "done"
	if err := a.UpdateTicket(context.Background(), "c1", "t1", &status, "ob1", []byte(`{}`)); err != nil {
		t.Fatalf("UpdateTicket() err = %v", err)
	}
	if fs.updatedTicket != "t1" {
		t.Errorf("updatedTicket = %q, want t1", fs.updatedTicket)
	}
	if fs.updatedFields == nil || fs.updatedFields.Status == nil || *fs.updatedFields.Status != "done" {
		t.Errorf("updatedFields = %+v, want Status=done", fs.updatedFields)
	}
}
