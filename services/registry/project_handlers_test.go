// project_handlers_test.go — handler tests for project CRUD, members, and agents.
// Shared test infra (fakeProjectStore, projectServer, happyProjectStore) is in project_helpers_test.go.
package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
)

func TestHandleListProjects(t *testing.T) {
	t.Run("query failure → 500", func(t *testing.T) {
		s := projectServer(&fakeProjectStore{listErr: errors.New("boom")}, nil, true)
		rec := httptest.NewRecorder()
		s.handleListProjects(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		s := projectServer(&fakeProjectStore{listItems: []ProjectListItem{{MyRole: "project.owner"}}}, nil, true)
		rec := httptest.NewRecorder()
		s.handleListProjects(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleCreateProject(t *testing.T) {
	t.Run("bad JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleCreateProject(rec, req(http.MethodPost, q, "{bad", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("missing fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleCreateProject(rec, req(http.MethodPost, q, `{"slug":"x"}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("bad slug → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleCreateProject(rec, req(http.MethodPost, q, `{"slug":"Bad Slug","display_name":"X"}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("duplicate slug → 409", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ps := &fakeProjectStore{createErr: errors.New(`duplicate key value violates unique constraint "projects_collective_id_slug_key"`)}
		projectServer(ps, nil, true).handleCreateProject(rec, req(http.MethodPost, q, `{"slug":"demo","display_name":"Demo"}`, nil))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleCreateProject(rec, req(http.MethodPost, q, `{"slug":"demo","display_name":"Demo"}`, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleGetProject(t *testing.T) {
	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ps := &fakeProjectStore{resolveErr: pgx.ErrNoRows}
		projectServer(ps, nil, true).handleGetProject(rec, req(http.MethodGet, q, "", slugPath(nil)))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, false).handleGetProject(rec, req(http.MethodGet, q, "", slugPath(nil)))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok composes overview", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ps := happyProjectStore()
		ps.agentMembers = []ProjectAgent{{AgentID: "a1", Name: "guide"}}
		projectServer(ps, nil, true).handleGetProject(rec, req(http.MethodGet, q, "", slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleUpdateProject(t *testing.T) {
	t.Run("no fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleUpdateProject(rec, req(http.MethodPatch, q, `{}`, slugPath(nil)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleUpdateProject(rec, req(http.MethodPatch, q, `{"display_name":"New"}`, slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleArchiveProject(t *testing.T) {
	rec := httptest.NewRecorder()
	projectServer(happyProjectStore(), nil, true).handleArchiveProject(rec, req(http.MethodPost, q, "", slugPath(nil)))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
}

func TestHandleProjectShares(t *testing.T) {
	// happyProjectStore + a workspaces store that resolves the member username,
	// and an acl store whose agent owner == the caller (vCaller).
	memberWS := &fakeWorkspaceStore{partnerID: "m1"}
	shareBody := `{"agent_id":"` + validAgentID + `","member_username":"noor","level":"bounded"}`

	t.Run("list 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleListProjectShares(rec, req(http.MethodGet, q, "", slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("create 200 (owner + member)", func(t *testing.T) {
		ps := happyProjectStore()
		ps.isMember = true
		rec := httptest.NewRecorder()
		projectServer(ps, memberWS, true).handleCreateProjectShare(rec, req(http.MethodPost, q, shareBody, slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("create not-a-member 409", func(t *testing.T) {
		ps := happyProjectStore()
		ps.isMember = false
		rec := httptest.NewRecorder()
		projectServer(ps, memberWS, true).handleCreateProjectShare(rec, req(http.MethodPost, q, shareBody, slugPath(nil)))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("create not-owner 403", func(t *testing.T) {
		ps := happyProjectStore()
		ps.isMember = true
		s := projectServer(ps, memberWS, true)
		s.acl = &fakeACLStore{owner: "someone-else", wsID: "w1"}
		rec := httptest.NewRecorder()
		s.handleCreateProjectShare(rec, req(http.MethodPost, q, shareBody, slugPath(nil)))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("delete 200", func(t *testing.T) {
		ps := happyProjectStore()
		rec := httptest.NewRecorder()
		projectServer(ps, memberWS, true).handleDeleteProjectShare(rec, req(http.MethodDelete, q, `{"agent_id":"`+validAgentID+`","member_username":"noor"}`, slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleAddProjectMember(t *testing.T) {
	t.Run("bad role → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleAddProjectMember(rec, req(http.MethodPost, q, `{"username":"noor","role_slug":"workspace.owner"}`, slugPath(nil)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("partner not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{partnerErr: pgx.ErrNoRows}
		projectServer(happyProjectStore(), ws, true).handleAddProjectMember(rec, req(http.MethodPost, q, `{"username":"ghost","role_slug":"project.member"}`, slugPath(nil)))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{partnerID: "p-noor"}
		projectServer(happyProjectStore(), ws, true).handleAddProjectMember(rec, req(http.MethodPost, q, `{"username":"noor","role_slug":"project.member"}`, slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleRemoveProjectMember(t *testing.T) {
	t.Run("sole owner → 409", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{partnerID: "p-sam"}
		ps := happyProjectStore()
		ps.ownerCount = 1
		ps.isOwner = true
		projectServer(ps, ws, true).handleRemoveProjectMember(rec, req(http.MethodDelete, q, "", slugPath(map[string]string{"username": "sam"})))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := &fakeWorkspaceStore{partnerID: "p-noor"}
		ps := happyProjectStore()
		ps.ownerCount = 2
		ps.removed = 1
		projectServer(ps, ws, true).handleRemoveProjectMember(rec, req(http.MethodDelete, q, "", slugPath(map[string]string{"username": "noor"})))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleAddProjectAgent(t *testing.T) {
	t.Run("invalid agent_id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleAddProjectAgent(rec, req(http.MethodPost, q, `{"agent_id":"not-a-uuid"}`, slugPath(nil)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("agent not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ps := happyProjectStore()
		ps.agentOwnerErr = pgx.ErrNoRows
		projectServer(ps, nil, true).handleAddProjectAgent(rec, req(http.MethodPost, q, `{"agent_id":"`+validAgentID+`"}`, slugPath(nil)))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("collective-owned agent (no owner) → 400, never inserted", func(t *testing.T) {
		// ADR-0094: project sharing delegates the OWNER's authority (ADR-0077);
		// an ownerless agent has nothing to delegate until an ADR defines it.
		rec := httptest.NewRecorder()
		ps := happyProjectStore()
		ps.agentOwner = ""
		projectServer(ps, nil, true).handleAddProjectAgent(rec, req(http.MethodPost, q, `{"agent_id":"`+validAgentID+`"}`, slugPath(nil)))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status=%d", rec.Code)
		}
	})
	t.Run("ok", func(t *testing.T) {
		rec := httptest.NewRecorder()
		projectServer(happyProjectStore(), nil, true).handleAddProjectAgent(rec, req(http.MethodPost, q, `{"agent_id":"`+validAgentID+`"}`, slugPath(nil)))
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d", rec.Code)
		}
	})
}

func TestHandleRemoveProjectAgent(t *testing.T) {
	rec := httptest.NewRecorder()
	ps := happyProjectStore()
	ps.removeAgentN = 1
	projectServer(ps, nil, true).handleRemoveProjectAgent(rec, req(http.MethodDelete, q, "", slugPath(map[string]string{"id": validAgentID})))
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
}
