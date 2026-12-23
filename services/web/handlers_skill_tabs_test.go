package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// --- skill editor tab structure ----------------------------------------------

// The editor must render exactly one .col-tabs group whose tabs are
// Frontmatter · Contents · Permissions · Tests · Activity · [Delete], with the
// Delete tab carrying the .col-tab-danger class and the Tests/Activity panels
// present. Mirrors agent_detail's tabbed layout.
func TestSkillEditor_TabStructure(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()

	// Exactly one Basecoat tab group (one role="tablist").
	if n := strings.Count(body, `role="tablist"`); n != 1 {
		t.Errorf("expected exactly 1 tablist group, got %d", n)
	}
	// All seven tabs present via their aria-controls handles.
	for _, tab := range []string{
		`aria-controls="frontmatter"`, `aria-controls="contents"`, `aria-controls="resources"`,
		`aria-controls="permissions"`, `aria-controls="tests"`, `aria-controls="activity"`,
		`aria-controls="delete"`,
	} {
		if !strings.Contains(body, tab) {
			t.Errorf("missing tab %s", tab)
		}
	}
	// Seven panels, one per tab.
	if n := strings.Count(body, `role="tabpanel"`); n != 7 {
		t.Errorf("expected 7 role=tabpanel divs, got %d", n)
	}
	// Delete is the destructive tab — its tab button keeps the danger class and
	// controls the delete panel.
	if !strings.Contains(body, `aria-controls="delete" aria-selected="false" tabindex="0" class="col-tab-danger"`) {
		t.Errorf("Delete tab must be .col-tab-danger")
	}
	// Tests panel holds the relocated eval guidance.
	if !strings.Contains(body, `id="tests"`) || !strings.Contains(body, "Silver eval suite") || !strings.Contains(body, "Run Silver") {
		t.Errorf("Tests tab/eval content missing")
	}
	// Activity panel renders a clear empty-state (the TODO note lives in the
	// template source as a Go-template comment, which html/template strips from
	// output, so we assert the user-visible empty state here).
	if !strings.Contains(body, `id="activity"`) || !strings.Contains(body, "No activity yet") {
		t.Errorf("Activity empty-state missing")
	}
	// Delete panel hosts the destructive action (the former list Delete button).
	if !strings.Contains(body, `action="/workspaces/kai/skills/sk-1/delete"`) {
		t.Errorf("Delete action form missing from editor")
	}
}

// Contents holds ONLY the body editor; the stores/references/scripts cards live
// in the new Resources tab, and Tests/evals live in the Tests tab.
func TestSkillEditor_ContentsHoldsBodyOnly_ResourcesHoldsRest(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	body := rec.Body.String()

	contents := body[strings.Index(body, `id="contents"`):strings.Index(body, `id="resources"`)]
	resources := body[strings.Index(body, `id="resources"`):strings.Index(body, `id="permissions"`)]

	// Contents = body editor + Save only — no Tests/Scripts/References cards.
	if strings.Contains(contents, "Test your skill") {
		t.Errorf("Tests section must not be in the Contents tab")
	}
	if strings.Contains(contents, "<h3>Scripts</h3>") || strings.Contains(contents, "References &amp; Assets") {
		t.Errorf("Scripts/References must have moved out of the Contents tab")
	}
	if !strings.Contains(contents, `name="body"`) {
		t.Errorf("Contents tab must keep the body editor")
	}
	// Resources = stores section + References & Assets + Scripts.
	if !strings.Contains(resources, "skill-stores-section") {
		t.Errorf("Resources tab must host the packaged-stores section")
	}
	if !strings.Contains(resources, "<h3>Scripts</h3>") || !strings.Contains(resources, "References &amp; Assets") {
		t.Errorf("Resources tab must hold the Scripts + References cards")
	}
}

// The edit Frontmatter tab renders the FULL agentskills.io spec fields (license,
// compatibility, allowed-tools, metadata KV editor + raw-JSON) and the non-spec
// Tags/Classification inputs are gone.
func TestSkillEditor_SpecFrontmatterFields(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	body := rec.Body.String()
	for _, id := range []string{
		`id="fm-license"`, `id="fm-compatibility"`, `id="fm-allowed-tools"`,
		`id="fm-metadata-rows"`, `id="fm-metadata-add"`, `id="skill-frontmatter-raw"`,
	} {
		if !strings.Contains(body, id) {
			t.Errorf("edit Frontmatter tab missing spec field %s", id)
		}
	}
	for _, gone := range []string{`id="fm-tags"`, `id="fm-classification"`} {
		if strings.Contains(body, gone) {
			t.Errorf("non-spec field must be removed: %s", gone)
		}
	}
}

// The wizard renders the SAME shared spec fields (license/compatibility/
// allowed-tools/metadata), the Confirm review reflects them, and the name field
// is unified to the shared id fm-name.
func TestSkillWizard_SpecFrontmatterFields(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillNew(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/new", "",
		map[string]string{"slug": "kai"}))
	body := rec.Body.String()
	for _, want := range []string{
		`id="fm-license"`, `id="fm-compatibility"`, `id="fm-allowed-tools"`, `id="fm-metadata-rows"`,
		`id="rev-license"`, `id="rev-compatibility"`, `id="rev-allowed-tools"`, `id="rev-metadata"`,
		`id="fm-name"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("wizard missing %s", want)
		}
	}
	for _, gone := range []string{`id="wiz-name"`, `id="fm-tags"`, `id="rev-tags"`, `id="rev-classification"`} {
		if strings.Contains(body, gone) {
			t.Errorf("wizard must not contain %s", gone)
		}
	}
}

// --- permissions two-list layout ----------------------------------------------

// The permissions fragment must split agents into an Enabled and a
// Disabled/available group with explicit headings.
func TestSkillAgentsFragment_TwoLists(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1/agents", http.StatusOK,
		`{"agents":[{"id":"ag-1","name":"reviewer","enabled":true},{"id":"ag-2","name":"poet","enabled":false}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSkillAgentsFragment(rec, ctxReq(http.MethodGet,
		"/workspaces/kai/skills/sk-1/agents", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if !strings.Contains(body, "<h4>Enabled</h4>") {
		t.Errorf("missing Enabled heading")
	}
	if !strings.Contains(body, "Disabled / available") {
		t.Errorf("missing Disabled/available heading")
	}
	// The enabled agent gets a Disable action; the disabled one gets Enable.
	enabledIdx := strings.Index(body, "<h4>Enabled</h4>")
	disabledIdx := strings.Index(body, "Disabled / available")
	enabledSection := body[enabledIdx:disabledIdx]
	disabledSection := body[disabledIdx:]
	if !strings.Contains(enabledSection, "reviewer") || !strings.Contains(enabledSection, "> Disable</button>") {
		t.Errorf("enabled agent (reviewer/Disable) not in Enabled group")
	}
	if !strings.Contains(disabledSection, "poet") || !strings.Contains(disabledSection, "> Enable</button>") {
		t.Errorf("disabled agent (poet/Enable) not in Disabled group")
	}
}

// --- handleWorkspaceSkillUpdateFrontmatter ------------------------------------

func TestHandleWorkspaceSkillUpdateFrontmatter_Success(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/skills/sk-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillUpdateFrontmatter(rec, ctxReq(http.MethodPost,
		"/workspaces/kai/skills/sk-1/frontmatter",
		`name=my-skill&frontmatter=%7B%22description%22%3A%22test%22%7D`,
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "#frontmatter") {
		t.Errorf("expected redirect to #frontmatter, got %q", loc)
	}
}

func TestHandleWorkspaceSkillUpdateFrontmatter_RegistryError(t *testing.T) {
	reg := newFake().
		on(http.MethodPut, "/v1/skills/sk-1", http.StatusInternalServerError, `{"error":"oops"}`).
		on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":""}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillUpdateFrontmatter(rec, ctxReq(http.MethodPost,
		"/workspaces/kai/skills/sk-1/frontmatter",
		"name=my-skill&frontmatter=%7B%7D",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (error page), got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "save failed") {
		t.Errorf("expected error message in body: %s", rec.Body.String())
	}
}

// --- handleWorkspaceSkillUpdateBody ------------------------------------------

func TestHandleWorkspaceSkillUpdateBody_Success(t *testing.T) {
	reg := newFake().on(http.MethodPut, "/v1/skills/sk-1", http.StatusOK, `{"status":"ok"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillUpdateBody(rec, ctxReq(http.MethodPost,
		"/workspaces/kai/skills/sk-1/body",
		"body=# My+skill",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("expected 303, got %d: %s", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); !strings.Contains(loc, "#contents") {
		t.Errorf("expected redirect to #contents, got %q", loc)
	}
}

func TestHandleWorkspaceSkillUpdateBody_RegistryError(t *testing.T) {
	reg := newFake().
		on(http.MethodPut, "/v1/skills/sk-1", http.StatusInternalServerError, `{"error":"oops"}`).
		on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":""}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillUpdateBody(rec, ctxReq(http.MethodPost,
		"/workspaces/kai/skills/sk-1/body",
		"body=hello",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 (error page), got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "save failed") {
		t.Errorf("expected error message in body: %s", rec.Body.String())
	}
}

// --- handleSkillAgentsFragment -----------------------------------------------

func TestHandleSkillAgentsFragment_Success(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1/agents", http.StatusOK,
		`{"agents":[{"id":"ag-1","name":"reviewer","enabled":true}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSkillAgentsFragment(rec, ctxReq(http.MethodGet,
		"/workspaces/kai/skills/sk-1/agents", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "reviewer") {
		t.Errorf("expected agent name in fragment body")
	}
}

func TestHandleSkillAgentsFragment_Empty(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1/agents", http.StatusOK, `{"agents":[]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSkillAgentsFragment(rec, ctxReq(http.MethodGet,
		"/workspaces/kai/skills/sk-1/agents", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "No agents") {
		t.Errorf("expected empty-state message in body: %s", rec.Body.String())
	}
}

// --- handleSkillAgentToggle --------------------------------------------------

func TestHandleSkillAgentToggle_Enable(t *testing.T) {
	reg := newFake().
		on(http.MethodPost, "/v1/agents/ag-1/skills", http.StatusOK, `{"status":"ok"}`).
		on(http.MethodGet, "/v1/skills/sk-1/agents", http.StatusOK,
			`{"agents":[{"id":"ag-1","name":"reviewer","enabled":true}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSkillAgentToggle(rec, ctxReq(http.MethodPost,
		"/workspaces/kai/skills/sk-1/agent-toggle",
		"agent_id=ag-1&enabled=true",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "reviewer") {
		t.Errorf("expected agent name in refreshed fragment")
	}
}

func TestHandleSkillAgentToggle_Disable(t *testing.T) {
	reg := newFake().
		on(http.MethodDelete, "/v1/agents/ag-1/skills/sk-1", http.StatusOK, `{"status":"ok"}`).
		on(http.MethodGet, "/v1/skills/sk-1/agents", http.StatusOK,
			`{"agents":[{"id":"ag-1","name":"reviewer","enabled":false}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSkillAgentToggle(rec, ctxReq(http.MethodPost,
		"/workspaces/kai/skills/sk-1/agent-toggle",
		"agent_id=ag-1&enabled=false",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
}
