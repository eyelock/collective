package bindings

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

// ---- Discussion bindings ----------------------------------------------------

func TestHandleListForumBindings_OK(t *testing.T) {
	fb := &fakeBindingStore{discBindings: []DiscussionBinding{{ID: "b1", AdapterType: "slack"}}}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/forums/"+vUUID+"/bindings", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleListForumBindings(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestHandleListForumBindings_BadID(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/forums/nope/bindings", "", vCaller, vSlug,
		map[string]string{"id": "nope"})
	bindingServer(&fakeBindingStore{}).HandleListForumBindings(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleCreateForumBinding_OK(t *testing.T) {
	fb := &fakeBindingStore{discCreateID: "new-binding-id"}
	body := `{"adapter_type":"slack","external_ref":"C12345","is_primary":true,"partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fb.createdDiscScopeType != "forum" {
		t.Errorf("scope_type = %q, want forum", fb.createdDiscScopeType)
	}
	if fb.createdDiscAdapterType != "slack" {
		t.Errorf("adapter_type = %q", fb.createdDiscAdapterType)
	}
	if !fb.createdDiscIsPrimary {
		t.Error("is_primary should be true")
	}
}

func TestHandleCreateForumBinding_MissingFields(t *testing.T) {
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", `{"adapter_type":"slack"}`, vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(&fakeBindingStore{}).HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400 (missing external_ref)", rec.Code)
	}
}

func TestHandleCreateForumBinding_UnknownAdapter(t *testing.T) {
	body := `{"adapter_type":"teams","external_ref":"x"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(&fakeBindingStore{}).HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", rec.Code)
	}
}

func TestHandleCreateDiscussionBinding_OK(t *testing.T) {
	fb := &fakeBindingStore{discCreateID: "d-bind-1"}
	body := `{"adapter_type":"email","external_ref":"thread@host","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/discussions/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	d := bindingServer(fb)
	d.Integrations = &fakeIntegrationStore{ownerKind: "email", ownerPartner: vCaller, ownerFound: true}
	d.HandleCreateDiscussionBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fb.createdDiscScopeType != "discussion" {
		t.Errorf("scope_type = %q, want discussion", fb.createdDiscScopeType)
	}
}

func TestHandleDeleteDiscussionBinding_OK(t *testing.T) {
	fb := &fakeBindingStore{scopeType: "forum", scopeID: vUUID, scopeFound: true}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/discussion/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleDeleteDiscussionBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if fb.deletedDiscID != vUUID {
		t.Errorf("deleted ID = %q, want %q", fb.deletedDiscID, vUUID)
	}
}

func TestHandleDeleteDiscussionBinding_StoreError(t *testing.T) {
	fb := &fakeBindingStore{scopeType: "forum", scopeID: vUUID, scopeFound: true, discDeleteErr: errors.New("db down")}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/discussion/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleDeleteDiscussionBinding(rec, r)
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.Code)
	}
}

// ---- Task bindings ----------------------------------------------------------

func TestHandleListTaskBindings_OK(t *testing.T) {
	fb := &fakeBindingStore{taskBindings: []TaskBinding{{ID: "tb1", AdapterType: "github-issues"}}}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/tickets/"+vUUID+"/bindings", "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleListTaskBindings(rec, r)
	if rec.Code != http.StatusOK {
		t.Errorf("status = %d, want 200", rec.Code)
	}
}

func TestHandleCreateTaskBinding_OK(t *testing.T) {
	fb := &fakeBindingStore{taskCreateID: "tb-new"}
	body := `{"adapter_type":"github-issues","external_ref":"acme/platform/7","is_primary":true,"partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/tickets/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	d := bindingServer(fb)
	d.Integrations = &fakeIntegrationStore{ownerKind: "github", ownerPartner: vCaller, ownerFound: true}
	d.HandleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if fb.createdTaskAdapterType != "github-issues" {
		t.Errorf("adapter_type = %q", fb.createdTaskAdapterType)
	}
	if !fb.createdTaskIsPrimary {
		t.Error("is_primary should be true")
	}
}

func TestHandleDeleteTaskBinding_OK(t *testing.T) {
	fb := &fakeBindingStore{taskBindingTicket: vUUID, taskBindingFound: true}
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/task/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	bindingServer(fb).HandleDeleteTaskBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	if fb.deletedTaskID != vUUID {
		t.Errorf("deleted ID = %q, want %q", fb.deletedTaskID, vUUID)
	}
}

// ---- Binding manage-authz (channel:manage via the registry, ADR-0015/0037) --

func TestHandleCreateForumBinding_DeniedWithoutChannelManage(t *testing.T) {
	srv := bindingServer(&fakeBindingStore{})
	srv.setPerms(&fakePerms{allow: false})
	body := `{"adapter_type":"slack","external_ref":"C12345"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug,
		map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}
}

func TestHandleDeleteDiscussionBinding_DeniedWithoutChannelManage(t *testing.T) {
	fb := &fakeBindingStore{scopeType: "forum", scopeID: vUUID, scopeFound: true}
	srv := bindingServer(fb)
	srv.setPerms(&fakePerms{allow: false})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/discussion/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	srv.HandleDeleteDiscussionBinding(rec, r)
	if rec.Code != http.StatusForbidden || fb.deletedDiscID != "" {
		t.Fatalf("status = %d deleted=%q, want 403 + no delete", rec.Code, fb.deletedDiscID)
	}
}

func TestHandleDeleteDiscussionBinding_UnknownBinding404(t *testing.T) {
	srv := bindingServer(&fakeBindingStore{scopeFound: false})
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodDelete, "/v1/bindings/discussion/"+vUUID, "", vCaller, vSlug,
		map[string]string{"id": vUUID})
	srv.HandleDeleteDiscussionBinding(rec, r)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

func TestMirrorFanout_ChecksChannelScopeThenCollective(t *testing.T) {
	// The manage check asks channel scope first, then falls back to collective.
	fp := &fakePerms{allow: false}
	srv := bindingServer(&fakeBindingStore{})
	srv.setPerms(fp)
	ok, err := srv.canManageDiscussionScope(context.Background(), "c-uuid", "forum", vUUID, vCaller)
	if err != nil || ok {
		t.Fatalf("ok=%v err=%v, want denied", ok, err)
	}
	if len(fp.calls) != 2 || fp.calls[0][1] != "channel" || fp.calls[1][1] != "collective" {
		t.Fatalf("scope order = %v, want channel then collective", fp.calls)
	}
}

// ---- The lender rule (partner creds bind only to forums the caller owns) ----

func lenderServer(owns bool, integOwner string) *Deps {
	srv := bindingServer(&fakeBindingStore{discCreateID: "b-new"})
	srv.setPerms(&fakePerms{allow: owns}) // channel-scope answer == collective answer here; owns drives both
	srv.Integrations = &fakeIntegrationStore{ownerPartner: integOwner, ownerFound: true}
	return srv
}

func TestCreateBinding_LenderRule_OwnIntegrationOwnForum_OK(t *testing.T) {
	srv := lenderServer(true, vCaller)
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCreateBinding_LenderRule_BorrowedIntegration_403(t *testing.T) {
	srv := lenderServer(true, "someone-else")
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (not the caller's integration)", rec.Code)
	}
}

func TestCreateBinding_LenderRule_AdminOnOthersForum_PersonalCreds_403(t *testing.T) {
	// Admin (collective-scope manage) but NOT the forum's owner: personal creds
	// are refused; collective-level integrations are the path.
	srv := bindingServer(&fakeBindingStore{discCreateID: "b-new"})
	srv.setPerms(&scopedPerms{channel: false, collective: true})
	srv.Integrations = &fakeIntegrationStore{ownerPartner: vCaller, ownerFound: true}
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (collective-level integration required)", rec.Code)
	}
	if got := rec.Body.String(); !strings.Contains(got, "collective-level integration") {
		t.Errorf("reason should steer to collective-level creds, got %s", got)
	}
}

func TestCreateBinding_LenderRule_CollectiveInstance_NonAdminOwner_403(t *testing.T) {
	// ADR-0091: owning the forum is not enough for a collective-owned instance —
	// channel-scope manage passes, the collective-scope integration:manage check
	// refuses.
	srv := bindingServer(&fakeBindingStore{discCreateID: "b-new"})
	srv.setPerms(&scopedPerms{channel: true, collective: false})
	srv.Integrations = &fakeIntegrationStore{ownerScope: integrations.OwnerScopeCollective, ownerFound: true}
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 (collective instances are admin-bound)", rec.Code)
	}
	if got := rec.Body.String(); !strings.Contains(got, "collective admin") {
		t.Errorf("reason should name the collective admin, got %s", got)
	}
}

func TestCreateBinding_LenderRule_CollectiveInstance_Admin_OK(t *testing.T) {
	// The admin path: collective-scope manage + integration:manage both answer
	// yes, so a collective instance binds — on anyone's forum.
	srv := bindingServer(&fakeBindingStore{discCreateID: "b-new"})
	srv.setPerms(&scopedPerms{channel: false, collective: true})
	srv.Integrations = &fakeIntegrationStore{ownerScope: integrations.OwnerScopeCollective, ownerFound: true}
	body := `{"adapter_type":"slack","external_ref":"C1","partner_integration_id":"11111111-1111-1111-1111-111111111111"}`
	rec := httptest.NewRecorder()
	r := ctxReq(http.MethodPost, "/v1/forums/"+vUUID+"/bindings", body, vCaller, vSlug, map[string]string{"id": vUUID})
	srv.HandleCreateForumBinding(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
}
