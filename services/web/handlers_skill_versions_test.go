package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const draftSkillJSON = `{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi",
  "lifecycle":{"grade":"silver","shield":"clean"},
  "versions":{"live":{"version_id":"v2","seq":2},"unpublished_changes":true,%s
    "draft":{"version_id":"v3","seq":3,"lifecycle":{"grade":"bronze","shield":""}}}}`

func editorWithVersions(t *testing.T, canPublish bool) string {
	t.Helper()
	can := `"can_publish":false,`
	if canPublish {
		can = `"can_publish":true,`
	}
	reg := newFake().
		on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK, strings.Replace(draftSkillJSON, "%s", can, 1)).
		on(http.MethodGet, "/v1/skills/sk-1/versions", http.StatusOK,
			`[{"id":"v3","seq":3,"is_draft":true,"grade":"bronze","created_at":"2026-10-30T08:00:00Z"},
			  {"id":"v2","seq":2,"is_live":true,"grade":"silver","created_at":"2026-10-29T08:00:00Z"},
			  {"id":"v1","seq":1,"grade":"","created_at":"2026-10-28T08:00:00Z"}]`).
		on(http.MethodGet, "/v1/skills/sk-1/live-history", http.StatusOK,
			`[{"from_seq":1,"to_seq":2,"actor_kind":"partner","actor_username":"kai","reason":"make live","occurred_at":"2026-10-29T08:00:00Z"}]`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	return rec.Body.String()
}

// ADR-0186: the editor says agents still run live, grades the draft, and the
// owner gets Make live plus a rollback on every non-live version.
func TestSkillEditor_UnpublishedDraft_Owner(t *testing.T) {
	body := editorWithVersions(t, true)
	for _, want := range []string{
		"Unpublished changes", "Agents still run v2", "draft v3", "🥉 Bronze",
		`action="/workspaces/kai/skills/sk-1/live"`, "Make live",
		`value="v1"`, "Roll back to this", "v1 → v2", "kai",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("editor missing %q", want)
		}
	}
	// No switch control on the version already live.
	if strings.Contains(body, `name="version_id" value="v2"`) {
		t.Error("live version offered a make-live button")
	}
}

func TestSkillEditor_UnpublishedDraft_EditorCannotPublish(t *testing.T) {
	body := editorWithVersions(t, false)
	if !strings.Contains(body, "Only the workspace owner can make changes live") {
		t.Error("an editor without skill:publish should be told who can publish")
	}
	if strings.Contains(body, `action="/workspaces/kai/skills/sk-1/live"`) {
		t.Error("an editor without skill:publish was offered a make-live form")
	}
}

func TestSkillEditor_NoEdits_ShowsLive(t *testing.T) {
	reg := newFake().on(http.MethodGet, "/v1/skills/sk-1", http.StatusOK,
		`{"id":"sk-1","name":"my-skill","frontmatter":"{}","body":"# Hi",
		  "versions":{"live":{"version_id":"v2","seq":2},"unpublished_changes":false,"draft":null,"can_publish":true}}`)
	s := newTestServer(t, reg, nil, nil)
	rec := httptest.NewRecorder()
	s.handleWorkspaceSkillEdit(rec, ctxReq(http.MethodGet, "/workspaces/kai/skills/sk-1/edit", "",
		map[string]string{"slug": "kai", "id": "sk-1"}))
	body := rec.Body.String()
	if !strings.Contains(body, "Live · v2") || strings.Contains(body, "Unpublished changes") {
		t.Errorf("want the plain live line, got notice: %v", strings.Contains(body, "Unpublished changes"))
	}
}

func TestHandleSkillMakeLive(t *testing.T) {
	t.Run("working copy → back to the editor with the new version", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/skills/sk-1/live", http.StatusOK,
			`{"live_version_id":"v3","live_seq":3,"changed":true}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleSkillMakeLive(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/live", "",
			map[string]string{"slug": "kai", "id": "sk-1"}))
		if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/workspaces/kai/skills/sk-1/edit?made_live=3" {
			t.Fatalf("got %d → %q", rec.Code, rec.Header().Get("Location"))
		}
		call := reg.lastTo(http.MethodPost, "/v1/skills/sk-1/live")
		if call == nil || !strings.Contains(string(call.body), `"version_id":""`) {
			t.Errorf("registry call = %+v, want an empty version_id (the working copy)", call)
		}
	})

	t.Run("rollback from the plugin editor returns there", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/skills/sk-1/live", http.StatusOK, `{"live_seq":1}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleSkillMakeLive(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/live",
			"version_id=v1&plugin_id=p1", map[string]string{"slug": "kai", "id": "sk-1"}))
		if loc := rec.Header().Get("Location"); loc != "/workspaces/kai/plugins/p1/skills/sk-1/edit?made_live=1" {
			t.Errorf("redirect = %q", loc)
		}
		if call := reg.lastTo(http.MethodPost, "/v1/skills/sk-1/live"); call == nil || !strings.Contains(string(call.body), `"version_id":"v1"`) {
			t.Errorf("registry call = %+v, want version v1", call)
		}
	})

	t.Run("a refusal comes back as an error flash", func(t *testing.T) {
		reg := newFake().on(http.MethodPost, "/v1/skills/sk-1/live", http.StatusForbidden,
			`{"status":"denied","reason":"missing permission: skill:publish"}`)
		s := newTestServer(t, reg, nil, nil)
		rec := httptest.NewRecorder()
		s.handleSkillMakeLive(rec, ctxReq(http.MethodPost, "/workspaces/kai/skills/sk-1/live", "",
			map[string]string{"slug": "kai", "id": "sk-1"}))
		if loc := rec.Header().Get("Location"); !strings.Contains(loc, "live_error=") || !strings.HasSuffix(loc, "#activity") {
			t.Errorf("redirect = %q, want a live_error back to the Activity tab", loc)
		}
	})
}
