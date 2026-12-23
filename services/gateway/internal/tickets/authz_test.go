package tickets

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ADR-0087: the anchor decides the gate. These tests drive each anchor's
// allowed / visible-but-denied / invisible paths through the real handlers,
// with the registry decision (perms) and party resolver (parties) faked at
// the seams.

// projectTicketDeps builds Deps whose loaded ticket is project-anchored and
// NOT authored by the caller, with the given project-scope grants for vCaller.
func projectTicketDeps(grants map[string]bool) (*Deps, *fakePermissionChecker) {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{
		ID: vUUID, ProjectID: authzProject, CreatedBy: authzStranger,
	}}
	perms := &fakePermissionChecker{allowed: grants}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = perms
	deps.Parties = &fakePartyChecker{parties: map[string][]string{}}
	return deps, perms
}

// --- project anchor ----------------------------------------------------------

func TestTicketAuthz_ProjectWrite_ContributeAllowed(t *testing.T) {
	deps, _ := projectTicketDeps(map[string]bool{
		permProjectContribute + "|project|" + authzProject: true,
	})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, `{"status":"in_progress"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_ProjectWrite_ReadOnlyIs403(t *testing.T) {
	// project:read makes the task visible; without contribute the write is a
	// 403 with a human reason (never a slug).
	deps, _ := projectTicketDeps(map[string]bool{
		permProjectRead + "|project|" + authzProject: true,
	})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, `{"status":"in_progress"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "project:") {
		t.Errorf("denial leaked a permission slug: %s", rec.Body.String())
	}
}

func TestTicketAuthz_ProjectNonMember_InvisibleIs404(t *testing.T) {
	// No grant at all → the task does not exist for this caller (silent denial).
	deps, _ := projectTicketDeps(map[string]bool{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleGetTicket(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_ProjectAuthor_SeesButCannotWrite(t *testing.T) {
	// The author always SEES their task (identity), but mutation goes through
	// the project gate alone (ADR-0087 §3).
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{
		ID: vUUID, ProjectID: authzProject, CreatedBy: vCaller,
	}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{allowed: map[string]bool{}} // no grants

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleGetTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("author GET = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r = ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, `{"status":"done"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("author PATCH = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_CreateInProject_Denied(t *testing.T) {
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{allowed: map[string]bool{}}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + authzProject + `","title":"fix","body":"details"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	deps.HandleCreateTicket(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_MoveIntoProject_TargetGateDenied(t *testing.T) {
	// Caller owns the standalone task but holds nothing at the target project.
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{ID: vUUID, CreatedBy: vCaller}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{allowed: map[string]bool{}}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + authzProject + `"}`
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, body, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

// --- source anchor -----------------------------------------------------------

func sourceTicketDeps(parties map[string][]string) *Deps {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{
		ID: vUUID, SourceKind: "review", SourceID: authzSource, CreatedBy: authzStranger,
	}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{allowed: map[string]bool{}}
	deps.Parties = &fakePartyChecker{parties: parties}
	return deps
}

func TestTicketAuthz_SourceParty_CanComment(t *testing.T) {
	deps := sourceTicketDeps(map[string][]string{"review|" + authzSource: {vCaller}})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/comments", `{"text":"on it"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleAddComment(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_SourceStranger_InvisibleIs404(t *testing.T) {
	deps := sourceTicketDeps(map[string][]string{"review|" + authzSource: {authzStranger}})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/comments", `{"text":"drive-by"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleAddComment(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_SpawnFromSource_NonPartyDenied(t *testing.T) {
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{})
	deps.Parties = &fakePartyChecker{parties: map[string][]string{}}
	rec := httptest.NewRecorder()
	body := `{"title":"follow up","body":"x","source_kind":"review","source_id":"` + authzSource + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	deps.HandleCreateTicket(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

// --- standalone anchor ---------------------------------------------------------

func TestTicketAuthz_StandaloneAssigneePartner_CanClose(t *testing.T) {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{
		ID: vUUID, CreatedBy: authzStranger, AssigneePartner: vCaller,
	}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/close", `{"resolution":"done"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleCloseTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_StandaloneAgentOwner_CanWrite(t *testing.T) {
	// An agent assignee admits its OWNER (ADR-0074 step-in).
	ts := &fakeTicketHandlerStore{
		ticket:      TicketSummary{ID: vUUID, CreatedBy: authzStranger, AssigneeAgent: authzAgent},
		agentOwners: map[string]string{authzAgent: vCaller},
	}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/promote", "", vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandlePromoteTicket(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_StandaloneStranger_InvisibleIs404(t *testing.T) {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{ID: vUUID, CreatedBy: authzStranger}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleGetTicket(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

// --- list filtering ------------------------------------------------------------

func TestTicketAuthz_ListFiltersToVisibleSet(t *testing.T) {
	ts := &fakeTicketHandlerStore{tickets: []TicketSummary{
		{ID: "t-mine", CreatedBy: vCaller},                                                   // authored → visible
		{ID: "t-assigned", CreatedBy: authzStranger, AssigneePartner: vCaller},               // assigned → visible
		{ID: "t-proj", CreatedBy: authzStranger, ProjectID: authzProject},                    // project:read → visible
		{ID: "t-proj2", CreatedBy: authzStranger, ProjectID: authzStranger},                  // no grant → hidden
		{ID: "t-src", CreatedBy: authzStranger, SourceKind: "review", SourceID: authzSource}, // party → visible
		{ID: "t-other", CreatedBy: authzStranger},                                            // stranger's standalone → hidden
	}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{allowed: map[string]bool{
		permProjectRead + "|project|" + authzProject: true,
	}}
	deps.Parties = &fakePartyChecker{parties: map[string][]string{"review|" + authzSource: {vCaller}}}

	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets", "", vCaller, vSlug, nil)
	deps.HandleListTickets(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var out []TicketSummary
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	got := map[string]bool{}
	for _, tk := range out {
		got[tk.ID] = true
	}
	for _, want := range []string{"t-mine", "t-assigned", "t-proj", "t-src"} {
		if !got[want] {
			t.Errorf("expected %s visible, got %v", want, got)
		}
	}
	for _, hidden := range []string{"t-proj2", "t-other"} {
		if got[hidden] {
			t.Errorf("expected %s hidden, got %v", hidden, got)
		}
	}
}

func TestTicketAuthz_ListMemoisesPerAnchor(t *testing.T) {
	// Three tickets in ONE project → exactly one registry decision.
	ts := &fakeTicketHandlerStore{tickets: []TicketSummary{
		{ID: "a", CreatedBy: authzStranger, ProjectID: authzProject},
		{ID: "b", CreatedBy: authzStranger, ProjectID: authzProject},
		{ID: "c", CreatedBy: authzStranger, ProjectID: authzProject},
	}}
	perms := &fakePermissionChecker{allowed: map[string]bool{
		permProjectRead + "|project|" + authzProject: true,
	}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = perms
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets", "", vCaller, vSlug, nil)
	deps.HandleListTickets(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if perms.calls != 1 {
		t.Errorf("registry decisions = %d, want 1 (memoised)", perms.calls)
	}
}

func TestTicketAuthz_PermCheckErrorIs500(t *testing.T) {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{ID: vUUID, CreatedBy: authzStranger, ProjectID: authzProject}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleGetTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (fail closed, not 404/200)", rec.Code)
	}
}

// TestTicketAuthz_WriteCheckErrorIs500 exercises RequireWrite's own error
// branch (distinct from RequireVisible's): the ticket must be VISIBLE first
// (here, via identity — the caller authored it) so canSee never touches
// Perms, then canWrite's project-anchor check errors.
func TestTicketAuthz_WriteCheckErrorIs500(t *testing.T) {
	ts := &fakeTicketHandlerStore{ticket: TicketSummary{ID: vUUID, ProjectID: authzProject, CreatedBy: vCaller}}
	deps := ticketHandlerDeps(ts, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPatch, "/v1/tickets/"+vUUID, `{"status":"done"}`, vCaller, vSlug, map[string]string{"id": vUUID})
	deps.HandleUpdateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (write-gate check failed)", rec.Code)
	}
}

// TestTicketAuthz_CreateInProject_PermCheckErrorIs500 covers RequireCreate's
// project-anchor branch when the registry decision itself errors.
func TestTicketAuthz_CreateInProject_PermCheckErrorIs500(t *testing.T) {
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{})
	deps.Perms = &fakePermissionChecker{err: errTest}
	rec := httptest.NewRecorder()
	body := `{"project_id":"` + authzProject + `","title":"fix","body":"details"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	deps.HandleCreateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

// TestTicketAuthz_CreateFromSource_PartyCheckErrorIs500 covers RequireCreate's
// source-anchor branch when the parties read errors.
func TestTicketAuthz_CreateFromSource_PartyCheckErrorIs500(t *testing.T) {
	deps := ticketHandlerDeps(&fakeTicketHandlerStore{}, &fakeTaskAdapter{})
	deps.Parties = &fakePartyChecker{err: errTest}
	rec := httptest.NewRecorder()
	body := `{"title":"x","body":"y","source_kind":"review","source_id":"` + authzSource + `"}`
	r := ctxReq(http.MethodPost, "/v1/tickets", body, vCaller, vSlug, nil)
	deps.HandleCreateTicket(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}
