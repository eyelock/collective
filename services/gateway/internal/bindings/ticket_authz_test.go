package bindings

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
	"github.com/eyelock/collective/services/gateway/internal/tickets"
)

// ADR-0087 §5: binding writes gate on the bound ticket's visibility/write
// authz, via TicketAuthz (*tickets.Deps.NewAuthz/RequireVisible/RequireWrite,
// called directly since this domain's move — ADR-0179 Tier 2 slice 9). These
// tests exercise that gate through the real bindings handlers
// (HandleCreateTaskBinding/HandleDeleteTaskBinding).

func bindingAuthzServer(fb *fakeBindingStore, ticket tickets.TicketSummary) *Deps {
	d := bindingServer(fb)
	ts := &fakeTicketStore{ticket: ticket}
	d.Tickets = ts
	d.TicketAuthz.Store = ts
	return d
}

func TestTicketAuthz_BindStrangerTicket_404(t *testing.T) {
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: authzStranger})
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_LenderRule_OthersIntegrationDenied(t *testing.T) {
	// The caller may write the ticket, but the partner-owned instance belongs
	// to someone else → 403 (ADR-0086 lender rule).
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	d.Integrations = &fakeIntegrationStore{
		ownerScope: integrations.OwnerScopePartner, ownerPartner: authzStranger, ownerFound: true,
	}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_LenderRule_OwnIntegrationAllowed(t *testing.T) {
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: vCaller})
	d.Integrations = &fakeIntegrationStore{ownerKind: "github",
		ownerScope: integrations.OwnerScopePartner, ownerPartner: vCaller, ownerFound: true,
	}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","partner_integration_id":"` + authzAgent + `"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

func TestTicketAuthz_UnbindStrangerTicket_404(t *testing.T) {
	fb := &fakeBindingStore{taskBindingTicket: vUUID, taskBindingFound: true}
	d := bindingAuthzServer(fb, tickets.TicketSummary{ID: vUUID, CreatedBy: authzStranger})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/task/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID})
	d.HandleDeleteTaskBinding(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if fb.deletedTaskID != "" {
		t.Error("binding must not be deleted on denial")
	}
}
