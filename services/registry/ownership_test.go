package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// Each write confirms that the item it names belongs to the workspace being
// acted in, and answers 404 otherwise.

// testSkillWsID is the workspace the import and update tests act in.
const testSkillWsID = "00000000-0000-0000-0000-00000000000a"

func skillInValidWs(context.Context, string) (string, error) { return testSkillWsID, nil }

// perAgentWorkspaces places each named agent in its own workspace; any other
// agent is in "ws-uuid".
type perAgentWorkspaces struct {
	*fakeWorkspaceStore
	agents map[string]string
}

func (f perAgentWorkspaces) WorkspaceOfAgent(_ context.Context, _, agentID string) (string, error) {
	if ws, ok := f.agents[agentID]; ok {
		return ws, nil
	}
	return "ws-uuid", nil
}

func bundleServer(ps *fakePluginStore) *server {
	return pluginServerWith(ps, func(s *server) {
		s.workspaces = perAgentWorkspaces{
			fakeWorkspaceStore: &fakeWorkspaceStore{resolveWsID: "ws-uuid", agentWsID: "ws-uuid"},
			agents:             map[string]string{"ag-elsewhere": "ws-other"},
		}
	})
}

func TestAttachSkill_NotThisWorkspacesSkillIsNotFound(t *testing.T) {
	ps := &fakePluginStore{
		attachRefused: true,
		attachSkillFn: func(context.Context, string, string) error { return nil },
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/skills", `{"skill_id":"sk-elsewhere"}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	pluginServer(ps).handleAttachSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestSkillUpdate_SkillFromAnotherWorkspaceIsNotFound(t *testing.T) {
	for name, call := range map[string]func(*server, http.ResponseWriter){
		"reimport": func(s *server, w http.ResponseWriter) {
			s.handleReimportSkill(w, reimportRequest(t, "sk-1", `{}`))
		},
		"check-update": func(s *server, w http.ResponseWriter) {
			s.handleCheckSkillUpdate(w, checkUpdateRequest(t, "sk-1"))
		},
	} {
		t.Run(name, func(t *testing.T) {
			ps := &fakePluginStore{
				getSkillWsForSkillFn: func(context.Context, string) (string, error) { return "ws-other", nil },
				getExternalImportFn: func(context.Context, string) (externalImportRow, bool, error) {
					t.Error("the import record must not be read")
					return externalImportRow{}, false, nil
				},
			}
			w := httptest.NewRecorder()
			call(pluginServer(ps), w)
			if w.Code != http.StatusNotFound {
				t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
			}
		})
	}
}

func TestBundleAdd_AgentFromAnotherWorkspaceIsNotFound(t *testing.T) {
	ps := &fakePluginStore{
		ensureAgentPluginFn: func(context.Context, string, string, string) (string, error) { return "pl-1", nil },
		setAgentPluginFn: func(context.Context, string, string) error {
			t.Error("the agent must not move")
			return nil
		},
	}
	r := pluginRequest("POST", "/v1/agents/ag-1/bundle/members", `{"agent_id":"ag-elsewhere"}`)
	r.SetPathValue("id", "ag-1")
	w := httptest.NewRecorder()
	bundleServer(ps).handleAgentBundleAdd(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestSetPrimaryAgent_AgentFromAnotherWorkspaceIsNotFound(t *testing.T) {
	ps := &fakePluginStore{
		getPluginWsFn: func(context.Context, string) (string, error) { return "ws-uuid", nil },
		setPrimaryAgentFn: func(context.Context, string, string) error {
			t.Error("the primary agent must not change")
			return nil
		},
		setAgentPluginFn: func(context.Context, string, string) error {
			t.Error("the agent must not move")
			return nil
		},
	}
	r := pluginRequest("PATCH", "/v1/plugins/pl-1/primary-agent", `{"agent_id":"ag-elsewhere"}`)
	r.SetPathValue("id", "pl-1")
	w := httptest.NewRecorder()
	bundleServer(ps).handleSetPrimaryAgent(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("want 404, got %d: %s", w.Code, w.Body.String())
	}
}

func TestBundleRemove_DetachesOnlyAMember(t *testing.T) {
	for name, tc := range map[string]struct {
		member bool
		want   int
	}{
		"member":     {true, http.StatusOK},
		"not member": {false, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			var got []string
			ps := &fakePluginStore{
				detachAgentFromBundleFn: func(_ context.Context, agentID, otherID string) (bool, error) {
					got = []string{agentID, otherID}
					return tc.member, nil
				},
			}
			r := pluginRequest("DELETE", "/v1/agents/ag-1/bundle/members/ag-2", "")
			r.SetPathValue("id", "ag-1")
			r.SetPathValue("other_id", "ag-2")
			w := httptest.NewRecorder()
			bundleServer(ps).handleAgentBundleRemove(w, r)
			if w.Code != tc.want {
				t.Fatalf("want %d, got %d: %s", tc.want, w.Code, w.Body.String())
			}
			if len(got) != 2 || got[0] != "ag-1" || got[1] != "ag-2" {
				t.Fatalf("detach called with %v", got)
			}
		})
	}
}
