package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
)

func TestIsSkillNameTaken(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want bool
	}{
		"refused rename":    {errSkillNameTaken, true},
		"working name":      {&pgconn.PgError{Code: "23505", ConstraintName: "skills_workspace_id_name_key"}, true},
		"live name wrapped": {fmt.Errorf("x: %w", &pgconn.PgError{Code: "23505", ConstraintName: "skills_workspace_live_name_key"}), true},
		"another unique":    {&pgconn.PgError{Code: "23505", ConstraintName: "plugin_skills_pkey"}, false},
		"anything else":     {errors.New("db down"), false},
	} {
		if got := isSkillNameTaken(tc.err); got != tc.want {
			t.Errorf("%s: isSkillNameTaken = %v, want %v", name, got, tc.want)
		}
	}
}

func wantNameTaken(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "already uses that name") {
		t.Fatalf("want 409 saying the name is taken, got %d: %s", w.Code, w.Body.String())
	}
}

// Every way of naming a skill says why when the name is taken, never a 500.
func TestSkillNameTakenIs409(t *testing.T) {
	ws := validWsUUID()
	taken := func() *fakePluginStore {
		return &fakePluginStore{
			getPluginWsFn:        func(context.Context, string) (string, error) { return ws, nil },
			getSkillWsForSkillFn: func(context.Context, string) (string, error) { return ws, nil },
			getSkillWithBodyFn: func(context.Context, string) (skillRow, error) {
				return skillRow{ID: "sk-1", Name: "old", Frontmatter: json.RawMessage(`{"description":"d"}`)}, nil
			},
			createSkillFn: func(context.Context, string, string, string, json.RawMessage, []byte, []byte) (skillRow, error) {
				return skillRow{}, errSkillNameTaken
			},
			updateSkillFn: func(context.Context, string, string, json.RawMessage, []byte, []byte) error {
				return errSkillNameTaken
			},
		}
	}
	const body = `{"name":"my-skill","frontmatter":{"description":"a skill"},"body":"text"}`

	t.Run("create in a plugin", func(t *testing.T) {
		r := pluginRequest(http.MethodPost, "/v1/plugins/pl-1/skills", body)
		r.SetPathValue("id", "pl-1")
		w := httptest.NewRecorder()
		pluginServer(taken()).handleCreateSkill(w, r)
		wantNameTaken(t, w)
	})
	t.Run("create in a workspace", func(t *testing.T) {
		r := pluginRequest(http.MethodPost, "/v1/workspaces/kai/skills", body)
		r.SetPathValue("slug", "kai")
		w := httptest.NewRecorder()
		s := pluginServerWith(taken(), func(s *server) {
			s.workspaces = &fakeWorkspaceStore{resolveWsID: ws, agentWsID: ws}
		})
		s.handleCreateWorkspaceSkill(w, r)
		wantNameTaken(t, w)
	})
	t.Run("rename", func(t *testing.T) {
		r := pluginRequest(http.MethodPut, "/v1/skills/sk-1", body)
		r.SetPathValue("id", "sk-1")
		w := httptest.NewRecorder()
		pluginServer(taken()).handleUpdateSkill(w, r)
		wantNameTaken(t, w)
	})
	t.Run("import", func(t *testing.T) {
		url, _ := newLocalGitRepo(t, map[string]string{
			"SKILL.md": "---\nname: property-law\ndescription: Property law expertise.\n---\n\nGuidance.\n",
		}, "")
		s := pluginServerWith(taken(), func(s *server) {
			s.workspaces = &fakeWorkspaceStore{resolveWsID: ws, agentWsID: ws}
		})
		w := httptest.NewRecorder()
		s.handleImportSkillFromGit(w, importRequest(t, `{"source_url":"`+url+`"}`))
		wantNameTaken(t, w)
	})
	t.Run("make live", func(t *testing.T) {
		vs := &fakeSkillVersionStore{makeLiveErr: &pgconn.PgError{Code: "23505", ConstraintName: "skills_workspace_live_name_key"}}
		w := httptest.NewRecorder()
		versionServer(vs, "partner", "skill:publish").handleMakeSkillLive(w, makeLiveRequest(""))
		wantNameTaken(t, w)
	})
}

// An upstream that renames a skill onto a taken name is refused the same way,
// whichever way the re-import takes it.
func TestReimportOntoTakenNameIs409(t *testing.T) {
	url, _ := newLocalGitRepo(t, map[string]string{
		"SKILL.md": "---\nname: property-law\ndescription: Property law expertise.\n---\n\nGuidance.\n",
	}, "")
	for name, tc := range map[string]struct {
		status  string
		promote bool
	}{
		"promotion": {status: "active", promote: true},
		"draft":     {status: "active"},
		"overwrite": {status: "rejected"},
	} {
		t.Run(name, func(t *testing.T) {
			ps := &fakePluginStore{
				getSkillImportStatusFn: func(context.Context, string) (string, error) { return tc.status, nil },
				getExternalImportFn: func(context.Context, string) (externalImportRow, bool, error) {
					return externalImportRow{SkillID: "sk-1", SourceURL: url}, true, nil
				},
				getSkillWithBodyFn: func(context.Context, string) (skillRow, error) { return skillRow{ID: "sk-1"}, nil },
				tryPromoteShadowFn: func(context.Context, string) (string, json.RawMessage, bool, error) {
					if tc.promote {
						return "", nil, false, errSkillNameTaken
					}
					return "", nil, false, nil
				},
				importSkillDraftFn: func(context.Context, string, string, json.RawMessage, string) (int, error) {
					return 0, errSkillNameTaken
				},
				updateSkillLiveFn: func(context.Context, string, string, json.RawMessage, []byte, []byte, string, string) error {
					return errSkillNameTaken
				},
			}
			s := reimportServer(ps, func(s *server) {
				s.workspaces = &fakeWorkspaceStore{resolveWsID: reimportWS, agentWsID: reimportWS}
				s.skillVersions = &fakeSkillVersionStore{}
			})
			w := httptest.NewRecorder()
			s.handleReimportSkill(w, reimportRequest(t, "sk-1", ""))
			wantNameTaken(t, w)
		})
	}
}
