package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// --- handleWorkspaceSkillsList (list markup) ----------------------------------

// The skills list mirrors the agents list: the skill name is a link to the
// editor, and there are NO per-row Edit/Delete buttons. A Description column is
// rendered (lifted out of frontmatter).
func TestHandleWorkspaceSkillsList_NameLinkNoRowButtons(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces/kai/skills", http.StatusOK,
		`{"skills":[{"id":"sk-1","name":"code-review","frontmatter":"{\"description\":\"Reviews code\"}"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillsList(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills", "",
		map[string]string{"slug": "kai"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// Name is a link to the editor.
	if !strings.Contains(body, `href="/workspaces/kai/skills/sk-1/edit"`) {
		t.Errorf("skill name should link to the editor: %s", body)
	}
	if !strings.Contains(body, "code-review") {
		t.Errorf("skill name missing")
	}
	// No per-row Delete form / button.
	if strings.Contains(body, "/skills/sk-1/delete") {
		t.Errorf("list must not contain a per-row Delete action")
	}
	if strings.Contains(body, ">Delete<") || strings.Contains(body, ">Edit<") {
		t.Errorf("list must not contain per-row Edit/Delete buttons")
	}
	// Description (lifted from frontmatter) is shown.
	if !strings.Contains(body, "Reviews code") {
		t.Errorf("description column should render the frontmatter description")
	}
}

// --- handleWorkspaceSkillNew (stepped wizard) ---------------------------------

// The new-skill page is a stepped wizard matching the New-Agent look: a
// numbered .col-wizard-nav header plus Next/Back/Create, with the body field
// kept as a <textarea data-rich> editor.
func TestHandleWorkspaceSkillNew_SteppedWizard(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillNew(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/new", "",
		map[string]string{"slug": "kai"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	if !strings.Contains(body, `class="col-wizard-nav"`) {
		t.Errorf("new-skill page must use the .col-wizard-nav stepped header")
	}
	// Numbered steps: Identify / Details / Body / Confirm.
	for _, step := range []string{"1 · Identify", "2 · Details", "3 · Body", "4 · Confirm"} {
		if !strings.Contains(body, step) {
			t.Errorf("wizard step header missing: %q", step)
		}
	}
	// Next/Back + final Create button.
	if !strings.Contains(body, "col-wizard-next") || !strings.Contains(body, "col-wizard-back") {
		t.Errorf("wizard must have Next/Back controls")
	}
	if !strings.Contains(body, "Create skill") {
		t.Errorf("wizard must have a Create skill button")
	}
	// Body stays a rich-text editor.
	if !strings.Contains(body, `name="body" data-rich`) {
		t.Errorf("skill body must remain a <textarea data-rich> editor")
	}
	// Posts to the workspace skills endpoint.
	if !strings.Contains(body, `action="/workspaces/kai/skills"`) {
		t.Errorf("wizard form should POST to the workspace skills endpoint")
	}
}

// --- handleWorkspaceSkillEdit -------------------------------------------------

func TestHandleWorkspaceSkillEdit_Success(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1",
		http.StatusOK, `{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "Edit skill") {
		t.Errorf("edit heading missing")
	}
}

func TestHandleWorkspaceSkillEdit_RegistryError(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-bad", http.StatusNotFound, `{"error":"not found"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-bad/edit", "",
		map[string]string{"slug": "kai", "id": "sk-bad"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (error page), got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "Could not load skill") {
		t.Errorf("error message missing")
	}
}

// --- handleWorkspaceSkillUpdate -----------------------------------------------

func TestHandleWorkspaceSkillUpdate_Success(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/skills/sk-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillUpdate(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1",
		"name=my-skill&frontmatter=%7B%7D&body=hello",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/workspaces/kai/skills" {
		t.Errorf("expected redirect to skills list, got %q", loc)
	}
}

func TestHandleWorkspaceSkillUpdate_RegistryError(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/skills/sk-1", http.StatusInternalServerError, `{"error":"oops"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillUpdate(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1",
		"name=my-skill&frontmatter=%7B%7D&body=hello",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (error page), got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "update skill failed") {
		t.Errorf("error message missing in body: %s", rec.Body.String())
	}
}

// --- handleWorkspaceSkillDelete -----------------------------------------------

func TestHandleWorkspaceSkillDelete_Success(t *testing.T) {
	reg := newFake().on(http.MethodDelete, "/v1/skills/sk-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillDelete(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/delete", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "/workspaces/kai/skills" {
		t.Errorf("expected redirect to skills list, got %q", loc)
	}
}

func TestHandleWorkspaceSkillDelete_IgnoresRegistryError(t *testing.T) {
	reg := newFake().on(http.MethodDelete, "/v1/skills/sk-bad", http.StatusNotFound, `{"error":"not found"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillDelete(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-bad/delete", "",
		map[string]string{"slug": "kai", "id": "sk-bad"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303 even on registry error, got %d", rec.Code)
	}
}
