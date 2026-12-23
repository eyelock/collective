package tickets

import (
	"context"
	"errors"
	"testing"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
)

// fakeTicketAdapterStore is a minimal AdapterStore for adapter unit tests.
type fakeTicketAdapterStore struct {
	projects   []TicketProjectSummary
	ticket     TicketSummary
	ticketErr  error
	createErr  error
	commentErr error
	closeErr   error
	updateErr  error
	created    *TicketInsert
	commented  *CommentInsert
	closedID   string
	resolution string
	updated    *TicketUpdate
}

func (f *fakeTicketAdapterStore) ListProjects(_ context.Context, _ string) ([]TicketProjectSummary, error) {
	return f.projects, nil
}
func (f *fakeTicketAdapterStore) CreateTicket(_ context.Context, t TicketInsert, _ []byte) error {
	f.created = &t
	return f.createErr
}
func (f *fakeTicketAdapterStore) GetTicket(_ context.Context, _, _ string) (TicketSummary, error) {
	return f.ticket, f.ticketErr
}
func (f *fakeTicketAdapterStore) AddComment(_ context.Context, c CommentInsert, _ []byte) error {
	f.commented = &c
	return f.commentErr
}
func (f *fakeTicketAdapterStore) CloseTicket(_ context.Context, _, ticketID, resolution, _ string, _ []byte) error {
	f.closedID = ticketID
	f.resolution = resolution
	return f.closeErr
}
func (f *fakeTicketAdapterStore) UpdateTicket(_ context.Context, _, _ string, fields TicketUpdate, _ string, _ []byte) error {
	f.updated = &fields
	return f.updateErr
}

func newTicketsAdapter(s AdapterStore) *DiscussionAdapter {
	return &DiscussionAdapter{Store: s}
}

func TestTicketsAdapter_Type(t *testing.T) {
	if got := newTicketsAdapter(&fakeTicketAdapterStore{}).Type(); got != "tickets" {
		t.Errorf("Type() = %q, want tickets", got)
	}
}

func TestTicketsAdapter_StartIngress_Noop(t *testing.T) {
	err := newTicketsAdapter(&fakeTicketAdapterStore{}).StartIngress(context.Background(), nil)
	if err != nil {
		t.Errorf("StartIngress() = %v, want nil", err)
	}
}

func TestTicketsAdapter_EditComment_Unsupported(t *testing.T) {
	_, err := newTicketsAdapter(&fakeTicketAdapterStore{}).EditComment(context.Background(), task.EditCommentRequest{})
	if !errors.Is(err, task.ErrUnsupported) {
		t.Errorf("EditComment() err = %v, want ErrUnsupported", err)
	}
}

func TestTicketsAdapter_DeleteComment_Unsupported(t *testing.T) {
	err := newTicketsAdapter(&fakeTicketAdapterStore{}).DeleteComment(context.Background(), task.DeleteCommentRequest{})
	if !errors.Is(err, task.ErrUnsupported) {
		t.Errorf("DeleteComment() err = %v, want ErrUnsupported", err)
	}
}

func TestTicketsAdapter_ListContainers(t *testing.T) {
	fs := &fakeTicketAdapterStore{projects: []TicketProjectSummary{
		{ID: "p1", DisplayName: "Alpha", Description: "first", Status: "active"},
		{ID: "p2", DisplayName: "Beta", Status: "active"},
	}}
	resp, err := newTicketsAdapter(fs).ListContainers(context.Background(), contract.ListContainersRequest{CollectiveID: "c1"})
	if err != nil || len(resp.Containers) != 2 {
		t.Fatalf("got %d containers, err=%v", len(resp.Containers), err)
	}
	for _, c := range resp.Containers {
		if c.Adapter != "tickets" {
			t.Errorf("Adapter = %q, want tickets", c.Adapter)
		}
	}
	if resp.Containers[0].Ref != "p1" {
		t.Errorf("first container Ref = %q, want p1", resp.Containers[0].Ref)
	}
}

// ADR-0072 §2: a Task is project-optional. An empty ContainerRef.Ref is a valid
// STANDALONE task (quick-capture), not an error — the store maps "" → NULL
// project_id. (Regression: the native spine previously rejected this, which broke
// quick-capture; external adapters keep their own container requirement.)
func TestTicketsAdapter_OpenTask_StandaloneAllowed(t *testing.T) {
	fs := &fakeTicketAdapterStore{}
	extRef, err := newTicketsAdapter(fs).OpenTask(context.Background(), task.OpenTaskRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		Title:        "Quick capture",
		Body:         "no project",
		// no ContainerRef → standalone
	})
	if err != nil {
		t.Fatalf("standalone OpenTask() err = %v, want nil (ADR-0072 project-optional)", err)
	}
	if fs.created == nil {
		t.Fatal("CreateTicket was not called for a standalone task")
	}
	if fs.created.ProjectID != "" {
		t.Errorf("standalone ProjectID = %q, want \"\" (→ NULL project_id)", fs.created.ProjectID)
	}
	if fs.created.Lifecycle != "draft" {
		t.Errorf("new ticket Lifecycle = %q, want draft", fs.created.Lifecycle)
	}
	if extRef.ThreadRef == "" {
		t.Error("ThreadRef must be non-empty")
	}
}

func TestTicketsAdapter_OpenTask_Success(t *testing.T) {
	fs := &fakeTicketAdapterStore{}
	extRef, err := newTicketsAdapter(fs).OpenTask(context.Background(), task.OpenTaskRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		ContainerRef: contract.Container{Adapter: "tickets", Ref: "proj-1"},
		Title:        "Fix the thing",
		Body:         "Details here",
	})
	if err != nil {
		t.Fatalf("OpenTask() err = %v", err)
	}
	if extRef.Adapter != "tickets" {
		t.Errorf("Adapter = %q, want tickets", extRef.Adapter)
	}
	if extRef.ThreadRef == "" || extRef.MessageRef == "" {
		t.Error("ThreadRef and MessageRef must be non-empty")
	}
	if extRef.ThreadRef != extRef.MessageRef {
		t.Error("initial ticket: ThreadRef and MessageRef should be equal")
	}
	if fs.created == nil {
		t.Fatal("CreateTicket was not called")
	}
	if fs.created.ProjectID != "proj-1" || fs.created.Title != "Fix the thing" || fs.created.CreatedBy != "p1" {
		t.Errorf("CreateTicket args wrong: %+v", fs.created)
	}
	if fs.created.Lifecycle != "draft" {
		t.Errorf("new ticket Lifecycle = %q, want draft (ADR-0072 §1)", fs.created.Lifecycle)
	}
	if fs.created.TicketID != extRef.ThreadRef {
		t.Errorf("ticketID mismatch: created=%q extRef=%q", fs.created.TicketID, extRef.ThreadRef)
	}
}

// ADR-0073: a task spawned from a collaboration carries source_kind/source_id
// through OpenTask into the insert, so that collaboration's Tasks list finds it.
func TestTicketsAdapter_OpenTask_WithSource(t *testing.T) {
	fs := &fakeTicketAdapterStore{}
	_, err := newTicketsAdapter(fs).OpenTask(context.Background(), task.OpenTaskRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		Title:        "Follow up",
		Body:         "from the review",
		SourceKind:   "review",
		SourceID:     "rev-1",
	})
	if err != nil {
		t.Fatalf("OpenTask() err = %v", err)
	}
	if fs.created == nil {
		t.Fatal("CreateTicket not called")
	}
	if fs.created.SourceKind != "review" || fs.created.SourceID != "rev-1" {
		t.Errorf("source not threaded into insert: kind=%q id=%q", fs.created.SourceKind, fs.created.SourceID)
	}
}

func TestTicketsAdapter_OpenTask_StoreError(t *testing.T) {
	fs := &fakeTicketAdapterStore{createErr: errors.New("db down")}
	_, err := newTicketsAdapter(fs).OpenTask(context.Background(), task.OpenTaskRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		ContainerRef: contract.Container{Ref: "p1"},
	})
	if err == nil {
		t.Error("expected error from store")
	}
}

func TestTicketsAdapter_CommentOnTask_Success(t *testing.T) {
	fs := &fakeTicketAdapterStore{}
	extRef, err := newTicketsAdapter(fs).CommentOnTask(context.Background(), task.CommentRequest{
		CollectiveID: "c1",
		Author:       contract.PartnerRef{PartnerID: "p1"},
		ExternalRef:  contract.ExternalRef{Adapter: "tickets", ThreadRef: "t1"},
		Body:         "looks good",
	})
	if err != nil {
		t.Fatalf("CommentOnTask() err = %v", err)
	}
	if extRef.ThreadRef != "t1" || extRef.MessageRef == "" || extRef.MessageRef == "t1" {
		t.Errorf("ExternalRef = %+v", extRef)
	}
	if fs.commented == nil || fs.commented.TicketID != "t1" || fs.commented.AuthorPartner != "p1" {
		t.Errorf("AddComment args wrong: %+v", fs.commented)
	}
}

func TestTicketsAdapter_CloseTask(t *testing.T) {
	fs := &fakeTicketAdapterStore{}
	extRef, err := newTicketsAdapter(fs).CloseTask(context.Background(), task.CloseTaskRequest{
		CollectiveID: "c1",
		ClosedBy:     contract.PartnerRef{PartnerID: "p1"},
		ExternalRef:  contract.ExternalRef{Adapter: "tickets", ThreadRef: "t1"},
		Resolution:   "fixed",
	})
	if err != nil {
		t.Fatalf("CloseTask() err = %v", err)
	}
	if extRef.ThreadRef != "t1" {
		t.Errorf("ExternalRef ThreadRef = %q, want t1", extRef.ThreadRef)
	}
	if fs.closedID != "t1" || fs.resolution != "fixed" {
		t.Errorf("CloseTicket args: id=%q resolution=%q", fs.closedID, fs.resolution)
	}
}

func TestTicketsAdapter_UpdateTask(t *testing.T) {
	fs := &fakeTicketAdapterStore{}
	title := "new title"
	status := "in_progress"
	_, err := newTicketsAdapter(fs).UpdateTask(context.Background(), task.UpdateTaskRequest{
		CollectiveID: "c1",
		ExternalRef:  contract.ExternalRef{Adapter: "tickets", ThreadRef: "t1"},
		Title:        &title,
		Status:       &status,
	})
	if err != nil {
		t.Fatalf("UpdateTask() err = %v", err)
	}
	if fs.updated == nil || *fs.updated.Title != title || *fs.updated.Status != status {
		t.Errorf("UpdateTicket args wrong: %+v", fs.updated)
	}
}
