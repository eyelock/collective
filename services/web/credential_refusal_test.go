package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

const addressRefusal = "changing smtp_host needs smtp_password entered again"

func editCredential(s *server, handler func(http.ResponseWriter, *http.Request), form url.Values) *httptest.ResponseRecorder {
	req := ctxReq(http.MethodPost, "/workspace/integrations/int-1/edit", form.Encode(), map[string]string{"id": "int-1"})
	rec := httptest.NewRecorder()
	handler(rec, req)
	return rec
}

// follow requests the redirect target with the cookies the redirect set.
func follow(t *testing.T, rec *httptest.ResponseRecorder, pathValues map[string]string) *http.Request {
	t.Helper()
	// A browser keeps the fragment to itself.
	target, _, _ := strings.Cut(rec.Header().Get("Location"), "#")
	req := ctxReq(http.MethodGet, target, "", pathValues)
	for _, c := range rec.Result().Cookies() {
		req.AddCookie(c)
	}
	return req
}

func TestEditCredential_ShowsWhyTheChangeWasRefused(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodGet, "/v1/workspaces/alice", http.StatusOK, `{"workspace_id":"ws-1"}`)
	reg.on(http.MethodGet, "/v1/workspaces/alice/stores", http.StatusOK, `{"stores":[]}`)
	reg.on(http.MethodGet, "/v1/admin/members", http.StatusOK, `{"members":[]}`)
	gw := newFake()
	gw.on(http.MethodPatch, "/v1/integrations/int-1", http.StatusBadRequest, `{"status":"denied","reason":"`+addressRefusal+`"}`)
	gw.on(http.MethodGet, "/v1/integrations", http.StatusOK, `{"integrations":[]}`)
	gw.on(http.MethodGet, "/v1/integration-kinds", http.StatusOK, kindsJSON)
	s := newTestServer(t, reg, gw, nil)
	form := url.Values{"smtp_host": {"mail.example.com"}}

	for name, tc := range map[string]struct {
		edit, page func(http.ResponseWriter, *http.Request)
		values     map[string]string
	}{
		"workspace": {s.handleCredentialEditPartner, s.handleSpinesWorkspace, map[string]string{"slug": "alice"}},
		"admin":     {s.handleCredentialEditAdmin, s.handleAdmin, nil},
	} {
		t.Run(name, func(t *testing.T) {
			rec := editCredential(s, tc.edit, form)
			if rec.Code != http.StatusSeeOther {
				t.Fatalf("code = %d: %s", rec.Code, rec.Body.String())
			}
			page := httptest.NewRecorder()
			tc.page(page, follow(t, rec, tc.values))
			if !strings.Contains(page.Body.String(), addressRefusal) {
				t.Errorf("page at %s does not show the reason", rec.Header().Get("Location"))
			}
		})
	}
}
