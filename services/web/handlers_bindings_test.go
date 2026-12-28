package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandleCreateForumBinding_Redirects(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/forums/f1/bindings", 200, `{"status":"ok","id":"b1"}`)
	srv := newTestServer(t, nil, gw, nil)
	form := strings.NewReader("adapter_type=slack&external_ref=C12345&is_primary=on")
	r := ctxReq(http.MethodPost, "/forums/f1/bindings", "", map[string]string{"id": "f1"})
	r.Body = http.NoBody
	r.PostForm = nil
	r2 := httptest.NewRequest(http.MethodPost, "/forums/f1/bindings", form)
	r2.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r2.SetPathValue("id", "f1")
	r2 = r2.WithContext(r.Context())
	rec := httptest.NewRecorder()
	srv.handleCreateForumBinding(rec, r2)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/forums/f1" {
		t.Errorf("Location = %q, want /forums/f1", loc)
	}
}

func TestHandleCreateDiscussionBinding_Redirects(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/discussions/d1/bindings", 200, `{"status":"ok","id":"b1"}`)
	srv := newTestServer(t, nil, gw, nil)
	form := strings.NewReader("adapter_type=email&external_ref=list@example.com")
	r := httptest.NewRequest(http.MethodPost, "/discussions/d1/bindings", form)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "d1")
	r = r.WithContext(ctxReq(http.MethodPost, "/x", "", nil).Context())
	rec := httptest.NewRecorder()
	srv.handleCreateDiscussionBinding(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/discussions/d1" {
		t.Errorf("Location = %q, want /discussions/d1", loc)
	}
}

func TestHandleDeleteDiscussionBinding_DefaultReturn(t *testing.T) {
	gw := newFake().on(http.MethodDelete, "/v1/bindings/discussion/b1", 200, `{"status":"ok"}`)
	srv := newTestServer(t, nil, gw, nil)
	r := httptest.NewRequest(http.MethodPost, "/bindings/discussion/b1/delete", nil)
	r.SetPathValue("id", "b1")
	r = r.WithContext(ctxReq(http.MethodPost, "/x", "", nil).Context())
	rec := httptest.NewRecorder()
	srv.handleDeleteDiscussionBinding(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/forums" {
		t.Errorf("Location = %q, want default /forums", loc)
	}
}

func TestHandleDeleteDiscussionBinding_CustomReturn(t *testing.T) {
	gw := newFake().on(http.MethodDelete, "/v1/bindings/discussion/b1", 200, `{"status":"ok"}`)
	srv := newTestServer(t, nil, gw, nil)
	form := strings.NewReader("return=/forums/f1")
	r := httptest.NewRequest(http.MethodPost, "/bindings/discussion/b1/delete", form)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "b1")
	r = r.WithContext(ctxReq(http.MethodPost, "/x", "", nil).Context())
	rec := httptest.NewRecorder()
	srv.handleDeleteDiscussionBinding(rec, r)
	if loc := rec.Header().Get("Location"); loc != "/forums/f1" {
		t.Errorf("Location = %q, want /forums/f1", loc)
	}
}

func TestHandleCreateTaskBinding_Redirects(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/tickets/t1/bindings", 200, `{"status":"ok","id":"tb1"}`)
	srv := newTestServer(t, nil, gw, nil)
	form := strings.NewReader("adapter_type=github-issues&external_ref=acme/platform/42")
	r := httptest.NewRequest(http.MethodPost, "/tickets/t1/bindings", form)
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	r.SetPathValue("id", "t1")
	r = r.WithContext(ctxReq(http.MethodPost, "/x", "", nil).Context())
	rec := httptest.NewRecorder()
	srv.handleCreateTaskBinding(rec, r)
	if rec.Code != http.StatusSeeOther {
		t.Errorf("status = %d, want 303", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/collab/task/t1" {
		t.Errorf("Location = %q, want /collab/task/t1", loc)
	}
}

func TestHandleDeleteTaskBinding_DefaultReturn(t *testing.T) {
	gw := newFake().on(http.MethodDelete, "/v1/bindings/ticket/tb1", 200, `{"status":"ok"}`)
	srv := newTestServer(t, nil, gw, nil)
	r := httptest.NewRequest(http.MethodPost, "/bindings/task/tb1/delete", nil)
	r.SetPathValue("id", "tb1")
	r = r.WithContext(ctxReq(http.MethodPost, "/x", "", nil).Context())
	rec := httptest.NewRecorder()
	srv.handleDeleteTaskBinding(rec, r)
	if loc := rec.Header().Get("Location"); loc != "/tickets" {
		t.Errorf("Location = %q, want default /tickets", loc)
	}
}

// ---- ADR-0070 binding picker: partner integration forwarding ----------------

func TestBindingBody_ForwardsPartnerIntegrationAndContainer(t *testing.T) {
	r := ctxReq(http.MethodPost, "/x",
		"adapter_type=slack&partner_integration_id=pi-1&container_id=C123&is_primary=on", nil)
	body := string(bindingBody(r))
	for _, want := range []string{
		`"partner_integration_id":"pi-1"`,
		`"container_id":"C123"`,
		`"adapter_type":"slack"`,
		`"external_ref":"C123"`, // back-compat: defaults to the picked container
		`"is_primary":true`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("bindingBody missing %s in %s", want, body)
		}
	}
}

func TestBindingBody_OmitsPartnerFieldsWhenAbsent(t *testing.T) {
	r := ctxReq(http.MethodPost, "/x", "adapter_type=slack&external_ref=C9", nil)
	body := string(bindingBody(r))
	if strings.Contains(body, "partner_integration_id") || strings.Contains(body, "container_id") {
		t.Errorf("empty partner fields should be omitted (collective fallback): %s", body)
	}
}

func TestHandleCreateForumBinding_ForwardsPartnerIntegration(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/forums/f1/bindings", 200, `{"status":"ok"}`)
	srv := newTestServer(t, nil, gw, nil)
	r := ctxReq(http.MethodPost, "/forums/f1/bindings",
		"adapter_type=slack&partner_integration_id=pi-1&container_id=C123&is_primary=on",
		map[string]string{"id": "f1"})
	rec := run(t, srv.handleCreateForumBinding, r)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("code = %d, want 303", rec.Code)
	}
	call := gw.lastTo(http.MethodPost, "/v1/forums/f1/bindings")
	if call == nil || !strings.Contains(string(call.body), `"partner_integration_id":"pi-1"`) {
		t.Errorf("forum binding should forward partner_integration_id, got %+v", call)
	}
}

func TestIntegrationsForSpine_Filters(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/integrations", 200,
		`{"integrations":[{"id":"1","adapter_type":"slack","display_name":"S","enabled_spines":["discuss"]},`+
			`{"id":"2","adapter_type":"jira","display_name":"J","enabled_spines":["tasks"]},`+
			`{"id":"3","adapter_type":"github-issues","display_name":"G","enabled_spines":["tasks"]},`+
			`{"id":"4","adapter_type":"github-repo","display_name":"StoreOnly","enabled_spines":["store"]}]}`)
	srv := newTestServer(t, nil, gw, nil)
	r := ctxReq(http.MethodGet, "/x", "", nil)
	out := srv.integrationsForSpine(r.Context(), testSession(), "tasks")
	if len(out) != 2 {
		t.Fatalf("want 2 Tasks-enabled credentials, got %d: %+v", len(out), out)
	}
	for _, pi := range out {
		if at, _ := pi["adapter_type"].(string); at == "slack" {
			t.Errorf("Discuss-only credential leaked into Tasks filter: %s", at)
		}
		if at, _ := pi["adapter_type"].(string); at == "github-repo" {
			t.Errorf("Store-only credential leaked into Tasks filter: %s", at)
		}
	}
}

func TestHandleListIntegrationContainers_Proxies(t *testing.T) {
	gw := newFake().on(http.MethodGet, "/v1/integrations/pi-1/containers", 200,
		`{"containers":[{"Ref":"C1","Name":"general"}],"next_cursor":""}`)
	srv := newTestServer(t, nil, gw, nil)
	r := ctxReq(http.MethodGet, "/integrations/pi-1/containers?name_filter=gen", "",
		map[string]string{"id": "pi-1"})
	rec := run(t, srv.handleListIntegrationContainers, r)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "general") {
		t.Fatalf("proxy code=%d body=%s", rec.Code, rec.Body.String())
	}
	call := gw.lastTo(http.MethodGet, "/v1/integrations/pi-1/containers")
	if call == nil || !strings.Contains(call.path, "name_filter=gen") {
		t.Errorf("query string not forwarded to gateway: %+v", call)
	}
}

// ---- "already bound" (409) is shown, not dropped -----------------------------

const boundConflict = `{"status":"denied","reason":"this external_ref is already bound"}`

func TestForumBindingAlreadyBoundIsShown(t *testing.T) {
	gw := newFake().
		on(http.MethodPost, "/v1/forums/f1/bindings", http.StatusConflict, boundConflict).
		on(http.MethodGet, "/v1/forums/f1", http.StatusOK, `{"name":"General","can_manage":true}`)
	srv := newTestServer(t, nil, gw, nil)
	rec := run(t, srv.handleCreateForumBinding, ctxReq(http.MethodPost, "/forums/f1/bindings",
		"adapter_type=slack&container_id=C1", map[string]string{"id": "f1"}))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || loc != "/forums/f1?err=binding_taken#integrations" {
		t.Fatalf("code = %d, Location = %q", rec.Code, loc)
	}
	path, _, _ := strings.Cut(loc, "#")
	page := run(t, srv.handleForumDetail, ctxReq(http.MethodGet, path, "", map[string]string{"id": "f1"}))
	if !strings.Contains(page.Body.String(), bindingTakenMessage) {
		t.Errorf("forum page does not say the reference is already bound")
	}
}

func TestTaskBindingAlreadyBoundIsShown(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/tickets/t1/bindings", http.StatusConflict, boundConflict)
	srv := newTestServer(t, nil, gw, nil)
	rec := run(t, srv.handleCreateTaskBinding, ctxReq(http.MethodPost, "/tickets/t1/bindings",
		"adapter_type=github-issues&container_id=acme/platform", map[string]string{"id": "t1"}))
	loc := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || loc != "/collab/task/t1?err=binding_taken" {
		t.Fatalf("code = %d, Location = %q", rec.Code, loc)
	}
	page := run(t, srv.handleCollabDetail, ctxReq(http.MethodGet, loc, "",
		map[string]string{"kind": "task", "id": "t1"}))
	if !strings.Contains(page.Body.String(), bindingTakenMessage) {
		t.Errorf("task page does not say the reference is already bound")
	}
}
