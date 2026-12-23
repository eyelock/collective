// tickets_wrapper_test.go — unit coverage for tickets_wrapper.go's
// composition-root glue: ticketsDeps() wiring, the three narrow adapters onto
// bindings/external_authors/transitions, and the seven thin *server
// forwarding handlers. No test file previously existed for this wrapper —
// bindings' final move (ADR-0179 Tier 2 slice 9) deleted the
// newTicketAuthz/requireTicketVisible/requireTicketWrite/
// buildTicketEventPayload wrappers this slice originally also carried (see
// tickets_wrapper.go's own doc comment); only the adapters + composition
// root + handler forwards remain, and this file covers exactly those.
package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// fakeTicketsWrapperStore is a minimal tickets.Store fake for this file's
// handler-forwarding tests — duplicated rather than shared with
// internal/tickets' own unexported fake (this package can't import it), the
// same pattern as bindings_fake_test.go's own duplication note.
type fakeTicketsWrapperStore struct {
	tickets []TicketSummary
	listErr error
}

var _ ticketStore = (*fakeTicketsWrapperStore)(nil)

func (f *fakeTicketsWrapperStore) ListProjects(_ context.Context, _ string) ([]TicketProjectSummary, error) {
	return nil, nil
}
func (f *fakeTicketsWrapperStore) CreateTicket(_ context.Context, _ tickets.TicketInsert, _ []byte) error {
	return nil
}
func (f *fakeTicketsWrapperStore) GetTicket(_ context.Context, _, _ string) (TicketSummary, error) {
	return TicketSummary{}, nil
}
func (f *fakeTicketsWrapperStore) ListTickets(_ context.Context, _ string, _ tickets.TicketFilter, _, _ int) ([]TicketSummary, error) {
	return f.tickets, f.listErr
}
func (f *fakeTicketsWrapperStore) UpdateTicket(_ context.Context, _, _ string, _ ticketUpdate, _ string, _ []byte) error {
	return nil
}
func (f *fakeTicketsWrapperStore) GetTicketLifecycle(_ context.Context, _, _ string) (string, error) {
	return "", nil
}
func (f *fakeTicketsWrapperStore) PromoteTicket(_ context.Context, _, _, _ string, _ []byte) error {
	return nil
}
func (f *fakeTicketsWrapperStore) AddComment(_ context.Context, _ commentInsert, _ []byte) error {
	return nil
}
func (f *fakeTicketsWrapperStore) ListComments(_ context.Context, _ string) ([]TicketCommentView, error) {
	return nil, nil
}
func (f *fakeTicketsWrapperStore) UpdateCommentByExternalRef(_ context.Context, _ tickets.CommentSelector, _ string) error {
	return nil
}
func (f *fakeTicketsWrapperStore) TombstoneCommentByExternalRef(_ context.Context, _ tickets.CommentSelector) error {
	return nil
}
func (f *fakeTicketsWrapperStore) CloseTicket(_ context.Context, _, _, _, _ string, _ []byte) error {
	return nil
}
func (f *fakeTicketsWrapperStore) AgentOwner(_ context.Context, _, _ string) (string, bool, error) {
	return "", false, nil
}

func ticketsWrapperServer(ts *fakeTicketsWrapperStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: happyResolver(),
		tickets:     ts,
		bindings:    &fakeBindingStore{},
	}
}

// --- ticketsDeps wiring -------------------------------------------------

func TestTicketsDeps_Wiring(t *testing.T) {
	ts := &fakeTicketsWrapperStore{}
	srv := ticketsWrapperServer(ts)
	deps := srv.ticketsDeps()

	if deps.Store != ts {
		t.Error("Deps.Store must be the server's tickets store")
	}
	if deps.Collectives == nil {
		t.Error("Deps.Collectives must be wired")
	}
	if deps.Logger == nil {
		t.Error("Deps.Logger must be wired")
	}
	if _, ok := deps.Bindings.(ticketsBindingsAdapter); !ok {
		t.Errorf("Deps.Bindings = %T, want ticketsBindingsAdapter", deps.Bindings)
	}
	if _, ok := deps.ExternalAuthors.(ticketsExternalAuthorsAdapter); !ok {
		t.Errorf("Deps.ExternalAuthors = %T, want ticketsExternalAuthorsAdapter", deps.ExternalAuthors)
	}
	if _, ok := deps.Supersession.(ticketsSupersessionAdapter); !ok {
		t.Errorf("Deps.Supersession = %T, want ticketsSupersessionAdapter", deps.Supersession)
	}
}

// --- ticketsBindingsAdapter ----------------------------------------------

func TestTicketsBindingsAdapter_MirrorMethods(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	a := ticketsBindingsAdapter{srv: srv}
	ctx := context.Background()

	// None of these return anything to assert on (they're fire-and-forget
	// fan-out to the still-flat bindings domain) — this proves the forward
	// doesn't panic when bindings has no bound adapters for the ticket.
	a.MirrorTaskComment(ctx, "c-uuid", vUUID, "spine-c1", "hello")
	a.MirrorTaskStatus(ctx, "c-uuid", vUUID, "done")
	a.MirrorTaskClose(ctx, "c-uuid", vUUID)
}

func TestTicketsBindingsAdapter_TaskScopeAdapters_NilBindings(t *testing.T) {
	srv := &server{logger: discardLogger()} // bindings intentionally nil
	a := ticketsBindingsAdapter{srv: srv}

	adapters, badge := a.TaskScopeAdapters(context.Background(), "c-uuid", vUUID)
	if adapters != nil || badge != "" {
		t.Errorf("TaskScopeAdapters with nil bindings = (%v, %q), want (nil, \"\")", adapters, badge)
	}
}

func TestTicketsBindingsAdapter_TaskScopeAdapters_WithBindings(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	a := ticketsBindingsAdapter{srv: srv}

	// fakeBindingStore.ListTaskBindings returns no rows; this still exercises
	// the non-nil-bindings branch (the ListTaskBindings + taskScopeAdapters
	// call), distinct from the nil-bindings short-circuit above.
	adapters, badge := a.TaskScopeAdapters(context.Background(), "c-uuid", vUUID)
	if adapters != nil || badge != "" {
		t.Errorf("TaskScopeAdapters with no bound adapters = (%v, %q), want (nil, \"\")", adapters, badge)
	}
}

// --- ticketsExternalAuthorsAdapter ----------------------------------------

func TestTicketsExternalAuthorsAdapter_ResolveScopeAuthors(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	a := ticketsExternalAuthorsAdapter{srv: srv}

	got := a.ResolveScopeAuthors(context.Background(), "c-uuid", nil, nil)
	if len(got) != 0 {
		t.Errorf("ResolveScopeAuthors with no addresses = %v, want empty", got)
	}
}

// --- ticketsSupersessionAdapter -------------------------------------------

func TestTicketsSupersessionAdapter_RungSupersededError(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	srv.transitions = &fakeTransitionsStore{}
	a := ticketsSupersessionAdapter{srv: srv}

	superseded, _, err := a.RungSupersededError(context.Background(), "c-uuid", "review", vUUID)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if superseded {
		t.Error("expected no superseding rung on a fresh fakeTransitionsStore")
	}
}

// --- thin *server forwarding handlers --------------------------------------

func TestHandleListTickets_Forwards(t *testing.T) {
	ts := &fakeTicketsWrapperStore{tickets: []TicketSummary{{ID: "t1", CreatedBy: vCaller}}}
	srv := ticketsWrapperServer(ts)
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets", "", vCaller, vSlug, nil)
	srv.handleListTickets(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateTicket_Forwards(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets", "notjson", vCaller, vSlug, nil)
	srv.handleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (bad JSON forwarded through to HandleCreateTicket): %s", rec.Code, rec.Body.String())
	}
}

func TestHandleGetTicket_Forwards(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/nope", "", vCaller, vSlug, map[string]string{"id": "nope"})
	srv.handleGetTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (bad id forwarded through to HandleGetTicket): %s", rec.Code, rec.Body.String())
	}
}

func TestHandleUpdateTicket_Forwards(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, `{"status":"invalid"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.handleUpdateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (bad status forwarded through to HandleUpdateTicket): %s", rec.Code, rec.Body.String())
	}
}

func TestHandlePromoteTicket_Forwards(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/nope/promote", "", vCaller, vSlug, map[string]string{"id": "nope"})
	srv.handlePromoteTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (bad id forwarded through to HandlePromoteTicket): %s", rec.Code, rec.Body.String())
	}
}

func TestHandleAddComment_Forwards(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/comments", `{"text":""}`, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.handleAddComment(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (empty text forwarded through to HandleAddComment): %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCloseTicket_Forwards(t *testing.T) {
	srv := ticketsWrapperServer(&fakeTicketsWrapperStore{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/nope/close", `{}`, vCaller, vSlug, map[string]string{"id": "nope"})
	srv.handleCloseTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (bad id forwarded through to HandleCloseTicket): %s", rec.Code, rec.Body.String())
	}
}
