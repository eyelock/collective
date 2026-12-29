package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// --- GET /workspaces/{slug}/skills/import -------------------------------------

func TestHandleWorkspaceSkillImportNew_RendersForm(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	r := ctxReq(http.MethodGet, "/workspaces/ws1/skills/import", "", map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillImportNew(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "Import a skill from git") {
		t.Fatalf("expected the import form in body, got:\n%s", w.Body.String())
	}
}

// --- POST /workspaces/{slug}/skills/import ------------------------------------

func TestHandleWorkspaceSkillImport_MissingSourceURL(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/import", "source_url=", map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillImport(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (form re-rendered with error), got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "Git URL is required") {
		t.Fatalf("expected the required-field error, got:\n%s", w.Body.String())
	}
	if len(reg.seen) != 0 {
		t.Fatalf("expected no registry calls when source_url is blank, got %d", len(reg.seen))
	}
}

func TestHandleWorkspaceSkillImport_RegistryError(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/import", http.StatusBadRequest,
		`{"status":"error","reason":"source_url is required"}`)
	s := newTestServer(t, reg, nil, nil)
	form := "source_url=" + url.QueryEscape("https://example.com/skills.git")
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/import", form, map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillImport(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (form re-rendered with registry error), got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "source_url is required") {
		t.Fatalf("expected the registry error surfaced, got:\n%s", w.Body.String())
	}
}

func TestHandleWorkspaceSkillImport_UnreadableResponse(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/import", http.StatusCreated, `{"not_id":"sk-1"}`)
	s := newTestServer(t, reg, nil, nil)
	form := "source_url=" + url.QueryEscape("https://example.com/skills.git")
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/import", form, map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillImport(w, r)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (form re-rendered), got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "unreadable") {
		t.Fatalf("expected the unreadable-response error, got:\n%s", w.Body.String())
	}
}

func TestHandleWorkspaceSkillImport_HappyPath(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/import", http.StatusCreated, `{"id":"sk-1"}`)
	gw := newFake()
	s := newTestServer(t, reg, gw, nil)
	form := "source_url=" + url.QueryEscape("https://example.com/skills.git")
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/import", form, map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillImport(w, r)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d: %s", w.Code, w.Body.String())
	}
	wantLoc := "/workspaces/ws1/skills/sk-1/edit?imported=1"
	if got := w.Header().Get("Location"); got != wantLoc {
		t.Fatalf("Location = %q, want %q", got, wantLoc)
	}
	if gw.lastTo(http.MethodPost, "/v1/skills/sk-1/security/runs") == nil {
		t.Fatal("expected a call to start the gateway security scan")
	}
}

func TestHandleWorkspaceSkillImport_SecurityScanFailureStillRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/import", http.StatusCreated, `{"id":"sk-1"}`)
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/skills/sk-1/security/runs", errMeterDown)
	s := newTestServer(t, reg, gw, nil)
	form := "source_url=" + url.QueryEscape("https://example.com/skills.git")
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/import", form, map[string]string{"slug": "ws1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillImport(w, r)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("security-scan failure must not block the redirect, got %d: %s", w.Code, w.Body.String())
	}
	wantLoc := "/workspaces/ws1/skills/sk-1/edit?imported=1"
	if got := w.Header().Get("Location"); got != wantLoc {
		t.Fatalf("Location = %q, want %q", got, wantLoc)
	}
}

// --- POST /workspaces/{slug}/skills/{id}/reimport (ADR-0152 honesty amendment) --

func TestHandleWorkspaceSkillReimport_HappyPath(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/sk-1/reimport", http.StatusOK, `{"id":"sk-1","import_status":"scanning"}`)
	gw := newFake()
	s := newTestServer(t, reg, gw, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/sk-1/reimport", "", map[string]string{"slug": "ws1", "id": "sk-1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillReimport(w, r)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 redirect, got %d: %s", w.Code, w.Body.String())
	}
	wantLoc := "/workspaces/ws1/skills/sk-1/edit?reimported=1"
	if got := w.Header().Get("Location"); got != wantLoc {
		t.Fatalf("Location = %q, want %q", got, wantLoc)
	}
	if gw.lastTo(http.MethodPost, "/v1/skills/sk-1/security/runs") == nil {
		t.Fatal("expected a call to start the gateway security scan")
	}
}

func TestHandleWorkspaceSkillReimport_RegistryError(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/sk-1/reimport", http.StatusBadRequest,
		`{"status":"error","reason":"this skill was not imported from git — nothing to re-import"}`)
	s := newTestServer(t, reg, nil, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/sk-1/reimport", "", map[string]string{"slug": "ws1", "id": "sk-1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillReimport(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 (editor re-rendered with error), got %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "nothing to re-import") {
		t.Fatalf("expected the named registry error surfaced, got:\n%s", w.Body.String())
	}
}

func TestHandleWorkspaceSkillReimport_SecurityScanFailureStillRedirects(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/sk-1/reimport", http.StatusOK, `{"id":"sk-1"}`)
	gw := newFake()
	gw.onErr(http.MethodPost, "/v1/skills/sk-1/security/runs", errMeterDown)
	s := newTestServer(t, reg, gw, nil)
	r := ctxReq(http.MethodPost, "/workspaces/ws1/skills/sk-1/reimport", "", map[string]string{"slug": "ws1", "id": "sk-1"})
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillReimport(w, r)

	if w.Code != http.StatusSeeOther {
		t.Fatalf("security-scan failure must not block the redirect, got %d: %s", w.Code, w.Body.String())
	}
	wantLoc := "/workspaces/ws1/skills/sk-1/edit?reimported=1"
	if got := w.Header().Get("Location"); got != wantLoc {
		t.Fatalf("Location = %q, want %q", got, wantLoc)
	}
}

// ADR-0186 §7: confirming over unpublished changes sends replace_draft.
func TestHandleWorkspaceSkillReimport_ReplaceDraft(t *testing.T) {
	reg := newFake()
	reg.on(http.MethodPost, "/v1/workspaces/ws1/skills/sk-1/reimport", http.StatusOK, `{"id":"sk-1","draft":true}`)
	s := newTestServer(t, reg, newFake(), nil)
	for form, want := range map[string]string{"replace_draft=1": `{"replace_draft":true}`, "": ""} {
		w := httptest.NewRecorder()
		s.handleWorkspaceSkillReimport(w, ctxReq(http.MethodPost, "/workspaces/ws1/skills/sk-1/reimport", form,
			map[string]string{"slug": "ws1", "id": "sk-1"}))
		if call := reg.lastTo(http.MethodPost, "/v1/workspaces/ws1/skills/sk-1/reimport"); call == nil || string(call.body) != want {
			t.Errorf("form %q: registry body = %+v, want %q", form, call, want)
		}
	}
}

// The editor of an imported skill with unpublished changes confirms before a
// re-import replaces them, and an upstream draft reads as a draft.
func TestSkillEditor_ImportedDraft(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"law","frontmatter":"{}","body":"b","import_status":"active",
		  "import":{"source_url":"https://example.invalid/r.git","resolved_commit_short":"abc1234","monitored":true},
		  "versions":{"live":{"version_id":"v2","seq":2},"unpublished_changes":true,"can_publish":true,
		    "draft":{"version_id":"v3","seq":3,"lifecycle":{"grade":"","shield":""}}}}`)
	s := newTestServer(t, reg, nil, nil)
	w := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(w, ctxReq(http.MethodGet, "/workspaces/ws1/skills/sk-1/edit?reimported=1", "",
		map[string]string{"slug": "ws1", "id": "sk-1"}))
	body := w.Body.String()
	for _, want := range []string{"Upstream taken as draft v3", "Agents keep running v2",
		`name="replace_draft" value="1"`, "replaces your unpublished changes"} {
		if !strings.Contains(body, want) {
			t.Errorf("editor missing %q", want)
		}
	}
}
