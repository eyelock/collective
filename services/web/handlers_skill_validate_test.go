package main

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// validateForm posts a draft to handleSkillValidate and returns the rendered
// findings fragment. The validate endpoint never calls the registry, so a nil
// fake is fine.
func validateForm(t *testing.T, name, frontmatter, body string) string {
	t.Helper()
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	form := url.Values{}
	form.Set("name", name)
	form.Set("frontmatter", frontmatter)
	form.Set("body", body)
	s.handleSkillValidate(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/validate",
		form.Encode(), map[string]string{"slug": "kai"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// validateFormForce posts an empty draft, optionally with an explicit Validate
// (force=1) vs an auto-check (no force).
func validateFormForce(t *testing.T, force bool) string {
	t.Helper()
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	form := url.Values{}
	form.Set("name", "")
	form.Set("frontmatter", "")
	form.Set("body", "")
	if force {
		form.Set("force", "1")
	}
	s.handleSkillValidate(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/validate",
		form.Encode(), map[string]string{"slug": "kai"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// An explicit Validate (force=1) on a blank draft must SPEAK — it surfaces the
// required-field errors instead of rendering an empty panel (the "no feedback"
// bug). Auto-check (no force) stays quiet on an untouched form.
func TestHandleSkillValidate_EmptyDraftForceShowsErrors(t *testing.T) {
	forced := validateFormForce(t, true)
	if !strings.Contains(forced, "alert-destructive") {
		t.Errorf("forced validate of a blank draft must render errors, got: %q", forced)
	}
	if !strings.Contains(forced, "body") {
		t.Errorf("forced validate should report the missing body, got: %q", forced)
	}
	quiet := validateFormForce(t, false)
	if strings.TrimSpace(quiet) != "" {
		t.Errorf("auto-check (no force) on a blank draft should stay quiet, got: %q", quiet)
	}
}

// A conformant, well-written draft yields no spec errors and the success badge.
func TestHandleSkillValidate_ValidDraft(t *testing.T) {
	body := validateForm(t, "code-review",
		`{"description":"Reviews Go code for security issues when the user shares a function or PR diff."}`,
		"# Review\n\nDo the thing.\n")
	if strings.Contains(body, "alert-destructive") {
		t.Errorf("a valid draft must not render an error alert: %s", body)
	}
	if !strings.Contains(body, "Looks good") {
		t.Errorf("a clean draft should render the success badge: %s", body)
	}
}

// A non-kebab name is a spec error AND surfaces the kebab-cased suggestion the
// validator would auto-apply — coaching, not silent rewriting.
func TestHandleSkillValidate_BadNameSurfacesSuggestion(t *testing.T) {
	body := validateForm(t, "My Skill",
		`{"description":"Reviews Go code for security issues when the user asks."}`,
		"# body")
	if !strings.Contains(body, "alert-destructive") {
		t.Errorf("a bad name should render an error alert: %s", body)
	}
	if !strings.Contains(body, "lowercase") {
		t.Errorf("expected the kebab-case name finding: %s", body)
	}
	if !strings.Contains(body, "my-skill") {
		t.Errorf("expected the NormalizedName suggestion (my-skill): %s", body)
	}
}

// Description over the 130-char catalog hint (but under the 1024 hard cap) is a
// warning, not an error.
func TestHandleSkillValidate_LongDescriptionWarns(t *testing.T) {
	desc := "Use this when reviewing Go code for security issues. " + strings.Repeat("Detail. ", 25)
	body := validateForm(t, "code-review",
		`{"description":"`+desc+`"}`, "# body")
	if strings.Contains(body, "alert-destructive") {
		t.Errorf("an over-hint description should warn, not error: %s", body)
	}
	if !strings.Contains(body, "alert-warning") || !strings.Contains(body, "skill catalog") {
		t.Errorf("expected the catalog-budget warning: %s", body)
	}
}

// Description over the 1024-char hard cap is a spec error.
func TestHandleSkillValidate_OverlongDescriptionErrors(t *testing.T) {
	desc := strings.Repeat("a", 1100)
	body := validateForm(t, "code-review", `{"description":"`+desc+`"}`, "# body")
	if !strings.Contains(body, "alert-destructive") {
		t.Errorf("a description over the hard cap should error: %s", body)
	}
	if !strings.Contains(body, "1024 characters or fewer") {
		t.Errorf("expected the hard-cap error message: %s", body)
	}
}

// A generic, no-"when" description is conformant (no spec error) but draws an
// advisory suggestion, rendered distinctly from spec findings.
func TestHandleSkillValidate_GenericDescriptionCoaches(t *testing.T) {
	body := validateForm(t, "code-review",
		`{"description":"A skill for code review."}`, "# body")
	if strings.Contains(body, "alert-destructive") {
		t.Errorf("a generic-but-valid description must not error: %s", body)
	}
	if !strings.Contains(body, "alert-info") || !strings.Contains(body, "Authoring suggestions") {
		t.Errorf("expected an advisory suggestion block: %s", body)
	}
	if !strings.Contains(body, "generic") {
		t.Errorf("expected the generic-description coaching text: %s", body)
	}
}

// An empty/untouched draft renders nothing — no noise before the author types.
func TestHandleSkillValidate_EmptyDraftIsQuiet(t *testing.T) {
	body := strings.TrimSpace(validateForm(t, "", "", ""))
	if body != "" {
		t.Errorf("an empty draft should render an empty fragment, got: %q", body)
	}
}

// The edit (tabbed) view renders the persistent Validate control: a Validate
// button, the auto-check toggle (default ON — unset prefs → checked), and the
// findings target wired to the validate + autocheck endpoints.
func TestSkillEditor_ValidateControlsPresent(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi"}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	body := rec.Body.String()
	for _, want := range []string{
		`id="skill-validate-btn"`, `id="skill-autocheck"`, `id="skill-findings"`,
		`data-validate-url="/workspaces/kai/skills/validate"`,
		`data-autocheck-url="/skills/autocheck"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("edit view missing validate control %q", want)
		}
	}
	// Default ON: with no stored preference, the box renders checked.
	if !strings.Contains(body, `id="skill-autocheck" checked`) {
		t.Errorf("auto-check must default to ON (checked) when no preference is stored")
	}
}

// The full agentskills.io spec frontmatter validates cleanly: license,
// compatibility, allowed-tools, and a metadata map are all recognised keys, so
// there are no errors and — crucially — no "not a recognised key" warnings (the
// editor no longer emits tags/classification).
func TestHandleSkillValidate_FullSpecFrontmatterClean(t *testing.T) {
	fm := `{"description":"Reviews Go code for security when the user shares a diff.",` +
		`"license":"MIT","compatibility":"Requires Go 1.23+",` +
		`"allowed-tools":"Bash(git:*) Read","metadata":{"author":"Jane","version":"1.0.0"}}`
	body := validateForm(t, "code-review", fm, "# Review\n\nDo it.\n")
	if strings.Contains(body, "alert-destructive") || strings.Contains(body, "alert-warning") {
		t.Errorf("full-spec frontmatter should validate with no errors/warnings: %s", body)
	}
	if strings.Contains(body, "not a recognised") {
		t.Errorf("spec fields must not produce unrecognised-key warnings: %s", body)
	}
	if !strings.Contains(body, "Looks good") {
		t.Errorf("expected the success badge: %s", body)
	}
}

// The autocheck toggle write-through persists the choice to the prefs store and
// returns 204.
func TestHandleSkillsAutocheckPref_WritesThrough(t *testing.T) {
	reg := newFake()
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleSkillsAutocheckPref(rec, ctxReq(http.MethodPost, "/skills/autocheck", "enabled=false", nil))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204, got %d", rec.Code)
	}
	put := reg.lastTo(http.MethodPut, "/v1/me/preferences")
	if put == nil {
		t.Fatalf("expected a PUT to the preferences endpoint")
	}
	if !strings.Contains(string(put.body), "skills.autocheck") || !strings.Contains(string(put.body), "false") {
		t.Errorf("pref body missing skills.autocheck=false: %s", string(put.body))
	}
}

// The new-skill wizard renders the same persistent control below the wizard card,
// and its body editor opts into line numbers (the description editor does not).
func TestSkillWizard_ValidateControlsPresent(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillNew(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/new", "",
		map[string]string{"slug": "kai"}))
	body := rec.Body.String()
	for _, want := range []string{
		`id="skill-validate-btn"`, `id="skill-autocheck"`, `id="skill-findings"`,
		`data-validate-url="/workspaces/kai/skills/validate"`,
		`name="body" data-rich data-line-numbers`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("wizard missing %q", want)
		}
	}
}
