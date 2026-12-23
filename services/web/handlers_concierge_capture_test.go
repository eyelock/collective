package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestHandleWorkspaceSkillEdit_capturedBodyPreloadsUnsaved covers the ADR-0158
// "append" landing: a stashed draft is popped into the body textarea with the
// review banner, exactly once (a plain refresh reverts to the saved body).
func TestHandleWorkspaceSkillEdit_capturedBodyPreloadsUnsaved(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"key-rotation","body":"original body","grade":"bronze"}`)
	s := newTestServer(t, reg, nil, nil)

	sess := testSession()
	s.stashCapturedBody(sess, "sk-1", "original body\n\nAPPENDED GOTCHA")

	render := func() string {
		r := httptest.NewRequest(http.MethodGet, "/workspaces/ws/skills/sk-1/edit", nil)
		r = r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, sess))
		r.SetPathValue("slug", "ws")
		r.SetPathValue("id", "sk-1")
		rec := httptest.NewRecorder()
		s.handleWorkspaceSkillEdit(rec, r)
		return rec.Body.String()
	}

	first := render()
	if !strings.Contains(first, "APPENDED GOTCHA") {
		t.Error("editor must pre-load the appended body")
	}
	if !strings.Contains(first, "click Save to keep it") {
		t.Error("editor must show the unsaved-review notice")
	}

	// One-shot: the stash is consumed, so a refresh reverts to the saved body.
	second := render()
	if strings.Contains(second, "APPENDED GOTCHA") {
		t.Error("stash must be consumed — a refresh should show only the saved body")
	}
	if strings.Contains(second, "click Save to keep it") {
		t.Error("the review notice must not persist past the one-shot render")
	}
}

// captureSession is a testSession carrying a short concierge conversation.
func captureSession() *session {
	s := testSession()
	s.Concierge = []conciergeTurn{
		{Role: "you", Text: "dinner ideas?"},
		{Role: "concierge", Text: "nothing published"},
	}
	return s
}

func captureReqWithSession(method, target, body string, sess *session) *http.Request {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	return r.WithContext(context.WithValue(r.Context(), sessionCtxKey{}, sess))
}

func TestHandleConciergeCapture_GET_rendersTranscriptAndOwnedWorkspacesOnly(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces", http.StatusOK,
		`{"workspaces":[{"slug":"kai","display_name":"Kai's Workspace","my_role":"workspace.owner"},{"slug":"pub","display_name":"Public","my_role":""}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleConciergeCapture(rec, captureReqWithSession(http.MethodGet, "/concierge/capture", "", captureSession()))

	out := rec.Body.String()
	if !strings.Contains(out, `value="kai"`) {
		t.Error("owned workspace must be an option")
	}
	if strings.Contains(out, `value="pub"`) {
		t.Error("public (empty my_role) workspace must be filtered out")
	}
	if !strings.Contains(out, "dinner ideas?") {
		t.Error("transcript must be rendered into the form")
	}
}

func TestHandleConciergeCapturePost_new_createsAndRedirectsToEditor(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/skills/draft-from-transcript", http.StatusOK,
		"{\"content\":\"---\\nname: dinner-ideas\\ndescription: d\\n---\\n# Dinner\\nbody\"}")
	reg := newFake().on(http.MethodPost, "/v1/workspaces/kai/skills", http.StatusCreated, `{"id":"sk-9"}`)
	s := newTestServer(t, reg, gw, nil)
	rec := httptest.NewRecorder()
	s.handleConciergeCapturePost(rec, captureReqWithSession(http.MethodPost, "/concierge/capture",
		"transcript=hi&slug=kai&mode=new", captureSession()))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status=%d want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if loc := rec.Header().Get("Location"); loc != "/workspaces/kai/skills/sk-9/edit#contents" {
		t.Errorf("redirect=%q, want the new skill's editor", loc)
	}
}

func TestHandleConciergeCapturePost_append_stashesAppendedBodyAndRedirects(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/skills/draft-from-transcript", http.StatusOK, `{"content":"NEW GOTCHA"}`)
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, `{"id":"sk-1","body":"original body"}`)
	s := newTestServer(t, reg, gw, nil)
	sess := captureSession()
	rec := httptest.NewRecorder()
	s.handleConciergeCapturePost(rec, captureReqWithSession(http.MethodPost, "/concierge/capture",
		"transcript=hi&slug=kai&mode=append&skill_id=sk-1", sess))

	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status=%d want 303 (body: %s)", rec.Code, rec.Body.String())
	}
	if sess.CapturedSkillID != "sk-1" {
		t.Errorf("stash skill id=%q, want sk-1", sess.CapturedSkillID)
	}
	if !strings.Contains(sess.CapturedSkillBody, "original body") || !strings.Contains(sess.CapturedSkillBody, "NEW GOTCHA") {
		t.Errorf("appended body must contain both original and addendum: %q", sess.CapturedSkillBody)
	}
}

func TestHandleConciergeCapturePost_validationErrors(t *testing.T) {
	s := newTestServer(t, nil, nil, nil)
	for _, form := range []string{
		"slug=kai&mode=new",                  // no transcript
		"transcript=hi&mode=new",             // no workspace
		"transcript=hi&slug=kai&mode=bogus",  // bad mode
		"transcript=hi&slug=kai&mode=append", // append without skill_id
	} {
		rec := httptest.NewRecorder()
		s.handleConciergeCapturePost(rec, captureReqWithSession(http.MethodPost, "/concierge/capture", form, captureSession()))
		if rec.Code != http.StatusBadRequest {
			t.Errorf("form %q: status=%d, want 400", form, rec.Code)
		}
	}
}

func TestHandleConciergeCapturePost_gatewayError_reRenders(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/skills/draft-from-transcript", http.StatusBadGateway, `{"error":"nope"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleConciergeCapturePost(rec, captureReqWithSession(http.MethodPost, "/concierge/capture",
		"transcript=hi&slug=kai&mode=new", captureSession()))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400 re-render", rec.Code)
	}
}

func TestHandleConciergeCapturePost_new_unparseableDraft_reRenders(t *testing.T) {
	gw := newFake().on(http.MethodPost, "/v1/skills/draft-from-transcript", http.StatusOK, `{"content":"no frontmatter here"}`)
	s := newTestServer(t, nil, gw, nil)
	rec := httptest.NewRecorder()
	s.handleConciergeCapturePost(rec, captureReqWithSession(http.MethodPost, "/concierge/capture",
		"transcript=hi&slug=kai&mode=new", captureSession()))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status=%d, want 400 for a SKILL.md with no frontmatter", rec.Code)
	}
}

func TestHandleConciergeCaptureSkills_listsWorkspaceSkills(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/workspaces/kai/skills", http.StatusOK,
		`{"skills":[{"id":"sk-1","name":"alpha"},{"id":"sk-2","name":"beta"}]}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleConciergeCaptureSkills(rec, captureReqWithSession(http.MethodGet, "/concierge/capture/skills?slug=kai", "", captureSession()))
	out := rec.Body.String()
	if !strings.Contains(out, "alpha") || !strings.Contains(out, `value="sk-2"`) {
		t.Errorf("skills not listed in fragment: %s", out)
	}
}

func TestConciergeTranscriptMarkdown(t *testing.T) {
	t.Run("empty turns → empty string", func(t *testing.T) {
		if got := conciergeTranscriptMarkdown(nil); got != "" {
			t.Errorf("want empty, got %q", got)
		}
	})

	t.Run("renders role labels and raw markdown, skips blanks", func(t *testing.T) {
		turns := []conciergeTurn{
			{Role: "you", Text: "How do I rotate keys?", At: time.Unix(1, 0)},
			{Role: "concierge", Text: "Use **collective keys rotate**."},
			{Role: "you", Text: "   "}, // blank → skipped
		}
		got := conciergeTranscriptMarkdown(turns)
		if !strings.Contains(got, "### You\n\nHow do I rotate keys?") {
			t.Errorf("missing You turn:\n%s", got)
		}
		if !strings.Contains(got, "### Concierge\n\nUse **collective keys rotate**.") {
			t.Errorf("missing Concierge turn:\n%s", got)
		}
		if strings.Count(got, "### ") != 2 {
			t.Errorf("blank turn should be skipped; got %d headings:\n%s", strings.Count(got, "### "), got)
		}
	})
}

func TestParseSkillMarkdown(t *testing.T) {
	t.Run("splits frontmatter into name + JSON + body", func(t *testing.T) {
		doc := "---\nname: key-rotation\ndescription: How to rotate keys safely.\n---\n# Rotating keys\n\nRun the command.\n"
		name, fmJSON, body, err := parseSkillMarkdown(doc)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if name != "key-rotation" {
			t.Errorf("name = %q, want key-rotation", name)
		}
		if !strings.Contains(string(fmJSON), `"description":"How to rotate keys safely."`) {
			t.Errorf("frontmatter JSON missing description: %s", fmJSON)
		}
		if !strings.Contains(body, "Run the command.") {
			t.Errorf("body missing content: %q", body)
		}
	})

	t.Run("tolerates a wrapping code fence", func(t *testing.T) {
		doc := "```markdown\n---\nname: x\ndescription: y\n---\nbody here\n```"
		name, _, body, err := parseSkillMarkdown(doc)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if name != "x" || !strings.Contains(body, "body here") {
			t.Errorf("fence not stripped: name=%q body=%q", name, body)
		}
	})

	t.Run("missing frontmatter → error", func(t *testing.T) {
		if _, _, _, err := parseSkillMarkdown("just a body, no frontmatter"); err == nil {
			t.Error("want error for missing frontmatter")
		}
	})
}

func TestCapturedBodyStashIsOneShotAndKeyed(t *testing.T) {
	s := &server{}
	sess := &session{}
	s.stashCapturedBody(sess, "sk-1", "BODY")

	if _, ok := s.takeCapturedBody(sess, "sk-2"); ok {
		t.Error("must not surface a stash for a different skill id")
	}
	body, ok := s.takeCapturedBody(sess, "sk-1")
	if !ok || body != "BODY" {
		t.Errorf("take = (%q, %v), want (BODY, true)", body, ok)
	}
	if _, ok := s.takeCapturedBody(sess, "sk-1"); ok {
		t.Error("stash must be one-shot — a refresh reverts to the saved body")
	}
}

func TestStripCodeFence(t *testing.T) {
	cases := map[string]struct{ in, want string }{
		"no fence":      {"---\nname: a\n---\nb", "---\nname: a\n---\nb"},
		"plain fence":   {"```\nhello\n```", "hello"},
		"labeled fence": {"```markdown\nhello\n```", "hello"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if got := stripCodeFence(c.in); got != c.want {
				t.Errorf("stripCodeFence(%q) = %q, want %q", c.in, got, c.want)
			}
		})
	}
}
