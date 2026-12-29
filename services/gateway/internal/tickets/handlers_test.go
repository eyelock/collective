package tickets

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/eyelock/collective/domain/contract"
	"github.com/eyelock/collective/domain/task"
	"github.com/eyelock/collective/services/gateway/internal/inbound"
)

// --- fakes ------------------------------------------------------------------

type fakeTicketHandlerStore struct {
	tickets       []TicketSummary
	listErr       error
	ticket        TicketSummary
	getErr        error
	comments      []TicketCommentView
	commErr       error
	updateErr     error
	addCommErr    error
	closeErr      error
	lifecycle     string
	lifecycleErr  error
	promoteErr    error
	promoteCalled bool
	agentOwners   map[string]string // agentID → owner partner (ADR-0087)
	agentOwnerErr error
}

func (f *fakeTicketHandlerStore) ListProjects(_ context.Context, _ string) ([]TicketProjectSummary, error) {
	return nil, nil
}
func (f *fakeTicketHandlerStore) CreateTicket(_ context.Context, _ TicketInsert, _ []byte) error {
	return nil
}
func (f *fakeTicketHandlerStore) GetTicket(_ context.Context, _, _ string) (TicketSummary, error) {
	return f.ticket, f.getErr
}
func (f *fakeTicketHandlerStore) ListTickets(_ context.Context, _ string, _ TicketFilter, limit, offset int) ([]TicketSummary, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if offset >= len(f.tickets) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.tickets) {
		end = len(f.tickets)
	}
	return f.tickets[offset:end], nil
}
func (f *fakeTicketHandlerStore) UpdateTicket(_ context.Context, _, _ string, _ TicketUpdate, _ string, _ []byte) error {
	return f.updateErr
}
func (f *fakeTicketHandlerStore) GetTicketLifecycle(_ context.Context, _, _ string) (string, error) {
	return f.lifecycle, f.lifecycleErr
}
func (f *fakeTicketHandlerStore) PromoteTicket(_ context.Context, _, _, _ string, _ []byte) error {
	f.promoteCalled = true
	return f.promoteErr
}
func (f *fakeTicketHandlerStore) AddComment(_ context.Context, _ CommentInsert, _ []byte) error {
	return f.addCommErr
}
func (f *fakeTicketHandlerStore) ListComments(_ context.Context, _ string) ([]TicketCommentView, error) {
	return f.comments, f.commErr
}
func (f *fakeTicketHandlerStore) CloseTicket(_ context.Context, _, _, _, _ string, _ []byte) error {
	return f.closeErr
}
func (f *fakeTicketHandlerStore) UpdateCommentByExternalRef(_ context.Context, _ CommentSelector, _ string) error {
	return nil
}
func (f *fakeTicketHandlerStore) TombstoneCommentByExternalRef(_ context.Context, _ CommentSelector) error {
	return nil
}
func (f *fakeTicketHandlerStore) AgentOwner(_ context.Context, _, agentID string) (string, bool, error) {
	owner, ok := f.agentOwners[agentID]
	return owner, ok, f.agentOwnerErr
}

type fakeTaskAdapter struct {
	openRef    contract.ExternalRef
	openErr    error
	openReq    *task.OpenTaskRequest // captured for assertions
	updateRef  contract.ExternalRef
	updateErr  error
	commentRef contract.ExternalRef
	commentErr error
	closeRef   contract.ExternalRef
	closeErr   error
}

func (a *fakeTaskAdapter) Type() string { return "tickets" }
func (a *fakeTaskAdapter) ListContainers(_ context.Context, _ contract.ListContainersRequest) (contract.ListContainersResponse, error) {
	return contract.ListContainersResponse{}, nil
}
func (a *fakeTaskAdapter) OpenTask(_ context.Context, req task.OpenTaskRequest) (contract.ExternalRef, error) {
	a.openReq = &req
	return a.openRef, a.openErr
}
func (a *fakeTaskAdapter) UpdateTask(_ context.Context, _ task.UpdateTaskRequest) (contract.ExternalRef, error) {
	return a.updateRef, a.updateErr
}
func (a *fakeTaskAdapter) CommentOnTask(_ context.Context, _ task.CommentRequest) (contract.ExternalRef, error) {
	return a.commentRef, a.commentErr
}
func (a *fakeTaskAdapter) EditComment(_ context.Context, _ task.EditCommentRequest) (contract.ExternalRef, error) {
	return contract.ExternalRef{}, task.ErrUnsupported
}
func (a *fakeTaskAdapter) DeleteComment(_ context.Context, _ task.DeleteCommentRequest) error {
	return task.ErrUnsupported
}
func (a *fakeTaskAdapter) CloseTask(_ context.Context, _ task.CloseTaskRequest) (contract.ExternalRef, error) {
	return a.closeRef, a.closeErr
}
func (a *fakeTaskAdapter) StartIngress(_ context.Context, _ task.SpineWriter) error { return nil }

func ticketHandlerDeps(ts *fakeTicketHandlerStore, ta *fakeTaskAdapter) *Deps {
	// Default: the loaded ticket is authored by the test caller, so the
	// ADR-0087 gates admit vCaller. Authz tests set their own author/anchor.
	if ts.ticket.CreatedBy == "" && ts.getErr == nil {
		ts.ticket.CreatedBy = vCaller
		if ts.ticket.ID == "" {
			ts.ticket.ID = vUUID
		}
	}
	return &Deps{
		Logger:      discardLogger(),
		Collectives: happyResolver(),
		Store:       ts,
		Task:        ta,
		// Default: no rung is superseded, so the freeze gate is a pass-through.
		// Tests exercising the gate inject their own fakeSupersession.
		Supersession: &fakeSupersession{},
		// Allow-all authz seams; denial-path tests inject restrictive fakes.
		Perms:   &fakePermissionChecker{},
		Parties: &fakePartyChecker{},
		// No-op bindings mirror; ADR-0135 comment-author-resolution tests
		// inject their own fakeBindingsMirror with adapters set.
		Bindings:        &fakeBindingsMirror{},
		ExternalAuthors: &fakeExternalAuthorsResolver{},
	}
}

// --- handleListTickets ------------------------------------------------------

func TestHandleListTickets_OK(t *testing.T) {
	ts := &fakeTicketHandlerStore{tickets: []TicketSummary{{ID: "t1", Title: "fix it"}}}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets", "", vCaller, vSlug, nil)
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandleListTickets(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestHandleListTickets_StoreError(t *testing.T) {
	ts := &fakeTicketHandlerStore{listErr: errors.New("boom")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets", "", vCaller, vSlug, nil)
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandleListTickets(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// TestHandleListTickets_FilterVisibleError covers the FilterVisible error
// branch (distinct from the raw ListTickets store error above): the raw
// fetch succeeds, but the per-anchor visibility check on a returned row
// errors out.
func TestHandleListTickets_FilterVisibleError(t *testing.T) {
	ts := &fakeTicketHandlerStore{tickets: []TicketSummary{
		{ID: "t1", CreatedBy: authzStranger, ProjectID: authzProject},
	}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets", "", vCaller, vSlug, nil)
	deps.HandleListTickets(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 (filtering failed)", rec.Code)
	}
}

// --- handleCreateTicket -----------------------------------------------------

func TestHandleCreateTicket_BadJSON(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets", "notjson", vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleCreateTicket_MissingFields(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets", `{"title":"x"}`, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (missing project_id)", rec.Code)
	}
}

func TestHandleCreateTicket_InvalidProjectID(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"project_id":"not-a-uuid","title":"fix","body":"details"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleCreateTicket_OK(t *testing.T) {
	ta := &fakeTaskAdapter{openRef: contract.ExternalRef{Adapter: "tickets", ThreadRef: "t-new"}}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + vUUID + `","title":"fix","body":"details"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

// ADR-0073: a task can be spawned from a collaboration. A valid source_kind +
// source_id pair is forwarded to OpenTask (so the spine stores the link).
func TestHandleCreateTicket_WithSource(t *testing.T) {
	ta := &fakeTaskAdapter{openRef: contract.ExternalRef{Adapter: "tickets", ThreadRef: "t-new"}}
	rec := httptest.NewRecorder()
	body := `{"title":"follow up","body":"from the review","source_kind":"review","source_id":"` + vUUID + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if ta.openReq == nil || ta.openReq.SourceKind != "review" || ta.openReq.SourceID != vUUID {
		t.Errorf("source not forwarded to OpenTask: %+v", ta.openReq)
	}
}

// Freeze gate (ADR-0074): a task spawned from a source rung the dial turned out
// of is rejected at the API tier, mirroring the web freeze (#130). Names the
// superseding rung; never reaches the task adapter.
func TestHandleCreateTicket_SupersededSource(t *testing.T) {
	ta := &fakeTaskAdapter{openRef: contract.ExternalRef{Adapter: "tickets", ThreadRef: "t-new"}}
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, ta)
	deps.Supersession = &fakeSupersession{superseded: true, reason: "superseded by consultancy eng-1"}
	rec := httptest.NewRecorder()
	body := `{"title":"follow up","body":"from the frozen review","source_kind":"review","source_id":"` + vUUID + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	deps.HandleCreateTicket(rec, r)
	if rec.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (frozen source rung); body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "consultancy") {
		t.Errorf("denial %q must name the superseding consultancy", rec.Body.String())
	}
	if ta.openReq != nil {
		t.Error("OpenTask must not run when the source rung is frozen")
	}
}

func TestHandleCreateTicket_SupersededCheckError(t *testing.T) {
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{})
	deps.Supersession = &fakeSupersession{err: errors.New("boom")}
	rec := httptest.NewRecorder()
	body := `{"title":"x","body":"y","source_kind":"review","source_id":"` + vUUID + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	deps.HandleCreateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateTicket_InvalidSourceKind(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"title":"x","body":"y","source_kind":"bogus","source_id":"` + vUUID + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (bad source_kind)", rec.Code)
	}
}

func TestHandleCreateTicket_SourcePairMismatch(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"title":"x","body":"y","source_kind":"review"}` // id missing
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (source_kind without source_id)", rec.Code)
	}
}

func TestHandleCreateTicket_AdapterError(t *testing.T) {
	ta := &fakeTaskAdapter{openErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + vUUID + `","title":"fix","body":"details"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateTicket_Standalone_NoProject_OK(t *testing.T) {
	// project_id is optional now (ADR-0072 §2): a standalone task is valid.
	ta := &fakeTaskAdapter{openRef: contract.ExternalRef{Adapter: "tickets", ThreadRef: "t-new"}}
	rec := httptest.NewRecorder()
	body := `{"title":"fix","body":"details"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateTicket_BothAssignees_Rejected(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"title":"fix","body":"details","assignee_partner":"` + vUUID + `","assignee_agent":"` + vUUID + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleCreateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (both assignees set)", rec.Code)
	}
}

// --- handlePromoteTicket ----------------------------------------------------

func TestHandlePromoteTicket_OK(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/promote", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandlePromoteTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandlePromoteTicket_BadID(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/nope/promote", "", vCaller, vSlug,
		map[string]string{"id": "nope"})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandlePromoteTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandlePromoteTicket_StoreError(t *testing.T) {
	ts := &fakeTicketHandlerStore{promoteErr: errors.New("boom")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/promote", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandlePromoteTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// --- handleGetTicket --------------------------------------------------------

func TestHandleGetTicket_BadID(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/nope", "", vCaller, vSlug, map[string]string{"id": "nope"})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleGetTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleGetTicket_NotFound(t *testing.T) {
	ts := &fakeTicketHandlerStore{getErr: pgx.ErrNoRows}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandleGetTicket(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}

// TestHandleGetTicket_StoreLookupError covers RequireVisible's generic-error
// branch — distinct from the pgx.ErrNoRows-is-404 case above.
func TestHandleGetTicket_StoreLookupError(t *testing.T) {
	ts := &fakeTicketHandlerStore{getErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandleGetTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500 (generic lookup failure, not 404)", rec.Code)
	}
}

func TestHandleGetTicket_OK(t *testing.T) {
	ts := &fakeTicketHandlerStore{
		ticket:   TicketSummary{ID: vUUID, Title: "fix it"},
		comments: []TicketCommentView{{ID: "c1", Body: "lgtm"}},
	}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandleGetTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

// ADR-0135: an unmapped external comment author gets the adapter badge when
// bindings resolves no member match.
func TestHandleGetTicket_UnmappedExternalAuthor_GetsBadge(t *testing.T) {
	ts := &fakeTicketHandlerStore{
		ticket:   TicketSummary{ID: vUUID, Title: "fix it"},
		comments: []TicketCommentView{{ID: "c1", Body: "hi", AuthorExternal: "gh-user"}},
	}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Bindings = &fakeBindingsMirror{adapters: []string{"github-issues"}, badge: "github-issues"}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleGetTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "GitHub") {
		t.Errorf("expected humanized badge in response: %s", rec.Body.String())
	}
}

// TestHumanizeAdapter covers every branch of the adapter→badge switch,
// including the empty-adapter and unrecognised-adapter fallbacks.
func TestHumanizeAdapter(t *testing.T) {
	cases := map[string]string{
		"slack":         "Slack",
		"github":        "GitHub",
		"github-issues": "GitHub",
		"email":         "Email",
		"":              "external",
		"discord":       "discord", // unrecognised → passthrough
	}
	for adapter, want := range cases {
		if got := humanizeAdapter(adapter); got != want {
			t.Errorf("humanizeAdapter(%q) = %q, want %q", adapter, got, want)
		}
	}
}

// --- handleUpdateTicket -----------------------------------------------------

func TestHandleUpdateTicket_BadStatus(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"status":"invalid"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleUpdateTicket_OK(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"status":"in_progress"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleUpdateTicket_StatusChange_MirrorsToBindings(t *testing.T) {
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{})
	fb := &fakeBindingsMirror{}
	deps.Bindings = fb
	rec := httptest.NewRecorder()
	body := `{"status":"done"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fb.statusCalls != 1 || fb.lastStatus != "done" {
		t.Errorf("MirrorTaskStatus calls=%d lastStatus=%q, want 1/done", fb.statusCalls, fb.lastStatus)
	}
}

func TestHandleUpdateTicket_NewVocab_Done_OK(t *testing.T) {
	// "done" is part of the new spine vocab (ADR-0072 §3).
	rec := httptest.NewRecorder()
	body := `{"status":"done"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleUpdateTicket_OldVocab_Open_Rejected(t *testing.T) {
	// The old "open"/"closed" vocab is no longer a valid spine status.
	rec := httptest.NewRecorder()
	body := `{"status":"open"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (old vocab)", rec.Code)
	}
}

func TestHandleUpdateTicket_ProjectMove_OK(t *testing.T) {
	// Moving a task into a project goes through a direct spine UpdateTicket.
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + vUUID + `"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

// TestHandleUpdateTicket_ProjectMovePermCheckError covers the handler's own
// target-project permission check (run when moving INTO a project), distinct
// from RequireWrite's error path: the write gate passes via identity (the
// ticket is standalone, authored by the caller, so canWrite never calls
// Perms), then the move-target check itself errors.
func TestHandleUpdateTicket_ProjectMovePermCheckError(t *testing.T) {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{ID: vUUID, CreatedBy: vCaller}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + authzProject + `"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// TestHandleUpdateTicket_TaskAdapterError covers the Task.UpdateTask error
// branch — the write gate passes, but the spine-write itself fails.
func TestHandleUpdateTicket_TaskAdapterError(t *testing.T) {
	ta := &fakeTaskAdapter{updateErr: errors.New("adapter down")}
	rec := httptest.NewRecorder()
	body := `{"status":"done"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// TestHandleUpdateTicket_ProjectMoveStoreError covers the spine-only
// project_id move's own store error path (Store.UpdateTicket), which runs
// AFTER the Task adapter write succeeds.
func TestHandleUpdateTicket_ProjectMoveStoreError(t *testing.T) {
	ts := &fakeTicketHandlerStore{updateErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + vUUID + `"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(ts, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleUpdateTicket_BothAssignees_Rejected(t *testing.T) {
	rec := httptest.NewRecorder()
	body := `{"assignee_partner":"` + vUUID + `","assignee_agent":"` + vUUID + `"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (both assignees set)", rec.Code)
	}
}

// --- handleAddComment -------------------------------------------------------

func TestHandleAddComment_EmptyText(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/comments", `{"text":""}`, vCaller, vSlug,
		map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{}).HandleAddComment(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleAddComment_OK(t *testing.T) {
	ta := &fakeTaskAdapter{commentRef: contract.ExternalRef{MessageRef: "c-new"}}
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, ta)
	fb := &fakeBindingsMirror{}
	deps.Bindings = fb
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/comments", `{"text":"lgtm"}`, vCaller, vSlug,
		map[string]string{"id": vUUID})
	deps.HandleAddComment(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fb.commentCalls != 1 {
		t.Errorf("MirrorTaskComment calls = %d, want 1", fb.commentCalls)
	}
}

// TestHandleAddComment_AdapterError covers the Task.CommentOnTask error
// branch — the write gate passes, but the spine-write itself fails.
func TestHandleAddComment_AdapterError(t *testing.T) {
	ta := &fakeTaskAdapter{commentErr: errors.New("adapter down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/comments", `{"text":"lgtm"}`, vCaller, vSlug,
		map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleAddComment(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// --- handleCloseTicket ------------------------------------------------------

func TestHandleCloseTicket_OK(t *testing.T) {
	ta := &fakeTaskAdapter{closeRef: contract.ExternalRef{ThreadRef: vUUID}}
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, ta)
	fb := &fakeBindingsMirror{}
	deps.Bindings = fb
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/close", `{"resolution":"fixed"}`, vCaller, vSlug,
		map[string]string{"id": vUUID})
	deps.HandleCloseTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fb.closeCalls != 1 {
		t.Errorf("MirrorTaskClose calls = %d, want 1", fb.closeCalls)
	}
}

func TestHandleCloseTicket_AdapterError(t *testing.T) {
	ta := &fakeTaskAdapter{closeErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/close", `{}`, vCaller, vSlug,
		map[string]string{"id": vUUID})
	ticketHandlerDeps(&fakeTicketHandlerStore{}, ta).HandleCloseTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleGetTicket_PersonalOriginMapsOnlyItsOwner(t *testing.T) {
	ts := &fakeTicketHandlerStore{
		ticket: TicketSummary{ID: vUUID, Title: "fix it"},
		comments: []TicketCommentView{{ID: "c1", Body: "hi", AuthorExternal: "kai-gh",
			ExternalOrigin: inbound.Origin{IntegrationID: "i1", Personal: true, OwnerPartnerID: "p-sam"}}},
	}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Bindings = &fakeBindingsMirror{adapters: []string{"github-issues"}, badge: "github-issues"}
	authors := &fakeExternalAuthorsResolver{hits: map[string]inbound.ResolvedAuthor{"kai-gh": {PartnerID: "p-kai", Username: "kai"}}}
	deps.ExternalAuthors = authors
	t.Cleanup(func() {
		// The comment is asked about by the integration it arrived through.
		want := inbound.ExternalAuthorRef{IntegrationID: "i1", Address: "kai-gh"}
		if len(authors.asked) != 1 || authors.asked[0] != want {
			t.Errorf("asked = %+v, want %+v", authors.asked, want)
		}
	})
	rec := httptest.NewRecorder()
	deps.HandleGetTicket(rec, ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID}))
	body := rec.Body.String()
	if strings.Contains(body, `"author_username":"kai"`) || !strings.Contains(body, `"author_external":"kai-gh"`) {
		t.Errorf("want the handle still external, got %s", body)
	}
}
