package bindings

// handlers_errors_test.go — error-branch and uncalled-variant coverage for
// handlers.go's binding CRUD handlers, closing the ADR-0179 Tier 2 slice 10
// diff-coverage gap. Companion to handlers_test.go (happy paths) and
// ticket_authz_test.go (the ADR-0087 §5 write-gate matrix).

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

func TestEnrichTaskDeepLinks_Slack(t *testing.T) {
	pid := "facade00-0000-0000-0000-000000000001"
	d := &Deps{Integrations: &fakeIntegrationStore{
		credsResult: map[string]string{"workspace_url": "https://acme.slack.com"},
	}}
	binds := []TaskBinding{{AdapterType: "slack", ExternalRef: "C1", PartnerIntegrationID: &pid}}
	d.enrichTaskDeepLinks(context.Background(), "c1", binds)
	if binds[0].DeepLink != "https://acme.slack.com/archives/C1" {
		t.Errorf("slack deep link = %q", binds[0].DeepLink)
	}
}

func TestHandleListDiscussionBindings_OK(t *testing.T) {
	fb := &fakeBindingStore{discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack"}}}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/discussions/"+vUUID+"/bindings", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleListDiscussionBindings(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestHandleListForumBindings_StoreError(t *testing.T) {
	fb := &fakeBindingStore{discListErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/forums/"+vUUID+"/bindings", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleListForumBindings(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateForumBinding_ManageCheckError(t *testing.T) {
	srv := bindingServer(&fakeBindingStore{})
	srv.setPerms(&fakePerms{err: errors.New("registry down")})
	body := `{"adapter_type":"slack","external_ref":"C12345"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateForumBinding_IntegrationLookupError(t *testing.T) {
	srv := bindingServer(&fakeBindingStore{})
	srv.Integrations = &fakeIntegrationStore{ownerErr: errors.New("lookup failed")}
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

// succeedThenErrPerms allows the first N HasPermission calls, then errors —
// used to pass the outer requireManageDiscussionScope gate (call 1: channel
// scope, owns=true short-circuits) and fail the LATER ForumBindingAuthz
// re-check inside the lender-rule branch (call 2), since both checks share
// the same Deps.Perms and would otherwise be indistinguishable.
type succeedThenErrPerms struct {
	okCalls int
	calls   int
}

func (f *succeedThenErrPerms) HasPermission(_ context.Context, _, _, _, _, _ string) (bool, error) {
	f.calls++
	if f.calls <= f.okCalls {
		return true, nil
	}
	return false, errors.New("registry down")
}

func TestHandleCreateForumBinding_OwnAuthzCheckError(t *testing.T) {
	// A partner-owned instance that the caller owns: the ForumBindingAuthz
	// re-check (line 297-299) errors when the registry call fails on its
	// SECOND invocation (the outer manage-gate must pass first).
	srv := bindingServer(&fakeBindingStore{})
	srv.setPerms(&succeedThenErrPerms{okCalls: 1})
	srv.Integrations = &fakeIntegrationStore{ownerPartner: vCaller, ownerFound: true}
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateForumBinding_StoreCreateError(t *testing.T) {
	fb := &fakeBindingStore{discCreateErr: errors.New("unique violation")}
	body := `{"adapter_type":"slack","external_ref":"C12345","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleDeleteDiscussionBinding_ScopeLookupError(t *testing.T) {
	fb := &fakeBindingStore{scopeErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/discussion/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleDeleteDiscussionBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleListTaskBindings_StoreError(t *testing.T) {
	fb := &fakeBindingStore{taskListErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID+"/bindings", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleListTaskBindings(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateTaskBinding_IntegrationLookupError(t *testing.T) {
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	d.Integrations = &fakeIntegrationStore{ownerErr: errors.New("lookup failed")}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateTaskBinding_CollectiveInstance_Admin_OK(t *testing.T) {
	// The collective-owned-instance admin path (line 455-458): integration:manage
	// passes, so a collective instance binds on the ticket.
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	d.setPerms(&fakePerms{allow: true})
	d.Integrations = &fakeIntegrationStore{ownerKind: "github", ownerScope: integrations.OwnerScopeCollective, ownerFound: true}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateTaskBinding_CollectiveInstance_NonAdmin_403(t *testing.T) {
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	d.setPerms(&fakePerms{allow: false})
	d.Integrations = &fakeIntegrationStore{ownerScope: integrations.OwnerScopeCollective, ownerFound: true}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestHandleCreateTaskBinding_AutoPromoteFails(t *testing.T) {
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	d.Tickets = &fakeTicketStore{ticket: tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller}, lifecycle: "draft", promoteErr: errors.New("db down")}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	d.Integrations = &fakeIntegrationStore{ownerKind: "github", ownerPartner: vCaller, ownerFound: true}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleCreateTaskBinding_StoreCreateError(t *testing.T) {
	fb := &fakeBindingStore{taskCreateErr: errors.New("unique violation")}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	d.Integrations = &fakeIntegrationStore{ownerKind: "github", ownerPartner: vCaller, ownerFound: true}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleDeleteTaskBinding_LookupError(t *testing.T) {
	fb := &fakeBindingStore{taskBindingTicketErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/task/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleDeleteTaskBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

func TestHandleDeleteTaskBinding_StoreDeleteError(t *testing.T) {
	fb := &fakeBindingStore{taskBindingTicket: vUUID, taskBindingFound: true, taskDeleteErr: errors.New("db down")}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/task/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	d.HandleDeleteTaskBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500: %s", rec.Code, rec.Body.String())
	}
}
