package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
)

// ADR-0134: editing skills in a COLLECTIVE workspace is gated by
// agent:manage_collective at collective scope, not skill:write at workspace
// scope. The partner path is unchanged. These tests drive the gate through the
// real handlers, asserting which (permission, scopeType) pair was checked.

// conformantSkill is a body+frontmatter pair that passes the ADR-0081 spec gate
// so the tests exercise the permission branch, not validation.
const conformantSkillBody = `{"name":"property-law","frontmatter":{"description":"Advises on UK residential property law for conveyancing matters end to end."},"body":"# Property Law\n\nGuidance on conveyancing.\n"}`

func TestCreateWorkspaceSkill_CollectiveWorkspace_RequiresManageCollective(t *testing.T) {
	var checked struct{ perm, scope string }
	ps := &fakePluginStore{
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-1", Name: name, Frontmatter: fm}, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: validWsUUID(), wsScope: "collective"}
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			checked.perm, checked.scope = perm, scopeType
			return perm == "agent:manage_collective" && scopeType == ScopeCollective, nil
		}}
	})
	r := pluginRequest("POST", "/v1/workspaces/__collective__/skills", conformantSkillBody)
	r.SetPathValue("slug", "__collective__")
	w := httptest.NewRecorder()
	s.handleCreateWorkspaceSkill(w, r)

	if w.Code != http.StatusCreated {
		t.Fatalf("collective-workspace skill create: want 201, got %d: %s", w.Code, w.Body.String())
	}
	if checked.perm != "agent:manage_collective" || checked.scope != ScopeCollective {
		t.Fatalf("gate checked (%q,%q), want (agent:manage_collective, collective)", checked.perm, checked.scope)
	}
}

func TestCreateWorkspaceSkill_CollectiveWorkspace_DeniesWithoutManageCollective(t *testing.T) {
	ps := &fakePluginStore{
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-1", Name: name, Frontmatter: fm}, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: "ws-collective", wsScope: "collective"}
		// A caller who holds skill:write on the workspace but NOT
		// agent:manage_collective at collective scope must be refused.
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			return perm == "skill:write" && scopeType == "workspace", nil
		}}
	})
	r := pluginRequest("POST", "/v1/workspaces/__collective__/skills", conformantSkillBody)
	r.SetPathValue("slug", "__collective__")
	w := httptest.NewRecorder()
	s.handleCreateWorkspaceSkill(w, r)

	if w.Code != http.StatusForbidden {
		t.Fatalf("collective-workspace skill create without manage_collective: want 403, got %d: %s", w.Code, w.Body.String())
	}
}

func TestCreateWorkspaceSkill_PartnerWorkspace_UsesSkillWrite(t *testing.T) {
	var checked struct{ perm, scope string }
	ps := &fakePluginStore{
		createSkillFn: func(_ context.Context, _, _, name string, fm json.RawMessage, _, _ []byte) (skillRow, error) {
			return skillRow{ID: "sk-1", Name: name, Frontmatter: fm}, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		// wsScope unset → defaults to "partner".
		s.workspaces = &fakeWorkspaceStore{resolveWsID: validWsUUID()}
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			checked.perm, checked.scope = perm, scopeType
			return perm == "skill:write" && scopeType == "workspace", nil
		}}
	})
	r := pluginRequest("POST", "/v1/workspaces/kai/skills", conformantSkillBody)
	r.SetPathValue("slug", "kai")
	w := httptest.NewRecorder()
	s.handleCreateWorkspaceSkill(w, r)

	if w.Code != http.StatusCreated {
		t.Fatalf("partner-workspace skill create: want 201, got %d: %s", w.Code, w.Body.String())
	}
	if checked.perm != "skill:write" || checked.scope != "workspace" {
		t.Fatalf("partner gate checked (%q,%q), want (skill:write, workspace)", checked.perm, checked.scope)
	}
}

func TestAttachSkill_CollectiveWorkspaceAgent_RequiresManageCollective(t *testing.T) {
	var checked struct{ perm, scope string }
	ps := &fakePluginStore{
		attachSkillFn: func(_ context.Context, _, _ string) error { return nil },
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{agentWsID: "ws-collective", wsScope: "collective"}
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, _ string) (bool, error) {
			checked.perm, checked.scope = perm, scopeType
			return perm == "agent:manage_collective" && scopeType == ScopeCollective, nil
		}}
	})
	r := pluginRequest("POST", "/v1/agents/agt-1/skills", `{"skill_id":"sk-1"}`)
	r.SetPathValue("id", "agt-1")
	w := httptest.NewRecorder()
	s.handleAttachSkill(w, r)

	if w.Code != http.StatusCreated {
		t.Fatalf("attach to collective-workspace agent: want 201, got %d: %s", w.Code, w.Body.String())
	}
	if checked.perm != "agent:manage_collective" || checked.scope != ScopeCollective {
		t.Fatalf("attach gate checked (%q,%q), want (agent:manage_collective, collective)", checked.perm, checked.scope)
	}
}

func TestWorkspaceOwnerScopeNotFound_Returns404(t *testing.T) {
	ps := &fakePluginStore{}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: "ws-x", wsScopeErr: pgx.ErrNoRows}
	})
	r := pluginRequest("POST", "/v1/workspaces/__collective__/skills", conformantSkillBody)
	r.SetPathValue("slug", "__collective__")
	w := httptest.NewRecorder()
	s.handleCreateWorkspaceSkill(w, r)
	if w.Code != http.StatusNotFound {
		t.Fatalf("missing workspace scope: want 404, got %d: %s", w.Code, w.Body.String())
	}
}
