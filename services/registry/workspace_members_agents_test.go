// workspace_members_agents_test.go — handler tests for workspace members and agents.
// Shared test infra (fakeWorkspaceStore, req, wsServer) is in workspace_helpers_test.go.
package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
)

// --- members ----------------------------------------------------------------

func TestHandleListWorkspaceMembers(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}
	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleListWorkspaceMembers(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.membersErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleListWorkspaceMembers(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleListWorkspaceMembers(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleAddWorkspaceMember(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}
	body := `{"username":"bob","role_slug":"workspace.co_admin"}`
	build := func(ws *fakeWorkspaceStore, rbac *fakeRBAC) *server {
		return &server{logger: discardLogger(), collectives: fakeResolver{id: "c-uuid"}, rbac: rbac, workspaces: ws}
	}

	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		build(happyWsStore(), &fakeRBAC{hasAllowed: false}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		build(happyWsStore(), &fakeRBAC{hasAllowed: true}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, "{bad", paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		build(happyWsStore(), &fakeRBAC{hasAllowed: true}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, `{"username":"bob"}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("partner not found → 404", func(t *testing.T) {
		ws := happyWsStore()
		ws.partnerErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		build(ws, &fakeRBAC{hasAllowed: true}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("role not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		build(happyWsStore(), &fakeRBAC{hasAllowed: true, resolveErr: pgx.ErrNoRows}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("add error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.addErr = errors.New("boom")
		rec := httptest.NewRecorder()
		build(ws, &fakeRBAC{hasAllowed: true, roleID: "r1"}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		build(happyWsStore(), &fakeRBAC{hasAllowed: true, roleID: "r1"}).handleAddWorkspaceMember(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleRemoveWorkspaceMember(t *testing.T) {
	paths := map[string]string{"slug": "team-x", "username": "bob"}

	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleRemoveWorkspaceMember(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("partner not found → 404", func(t *testing.T) {
		ws := happyWsStore()
		ws.partnerErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleRemoveWorkspaceMember(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("sole owner → 409", func(t *testing.T) {
		ws := happyWsStore()
		ws.ownerCount = 1
		ws.isOwner = true
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleRemoveWorkspaceMember(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("owner-count error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.ownerCountErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleRemoveWorkspaceMember(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("remove error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.removeErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleRemoveWorkspaceMember(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		ws := happyWsStore()
		ws.removed = 2
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleRemoveWorkspaceMember(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- workspace agents -------------------------------------------------------

func TestHandleListWorkspaceAgents(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}
	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleListWorkspaceAgents(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.wsAgentsErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleListWorkspaceAgents(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleListWorkspaceAgents(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

func TestHandleCreateAgentInWorkspace(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}

	t.Run("denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, `{"name":"A"}`, paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, "{bad", paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing name → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, `{"name":"  "}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("bad classification → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, `{"name":"A","classification":"wizard"}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("duplicate → 409", func(t *testing.T) {
		ws := happyWsStore()
		ws.createAgentErr = errors.New(`duplicate key value violates unique constraint "agents_collective_owner_name"`)
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, `{"name":"A"}`, paths))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("create error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.createAgentErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, `{"name":"A"}`, paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success applies classification + response_field defaults", func(t *testing.T) {
		ws := happyWsStore()
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateAgentInWorkspace(rec, req(http.MethodPost, q, `{"name":"A"}`, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ws.createdAgent.Classification != "assistant" || ws.createdAgent.ResponseField != "answer" {
			t.Errorf("defaults not applied: %+v", ws.createdAgent)
		}
	})
}

func TestHandleDeleteAgent(t *testing.T) {
	paths := map[string]string{"id": "a1"}

	t.Run("agent not found → 404", func(t *testing.T) {
		ws := happyWsStore()
		ws.agentWsErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteAgent(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		ws := happyWsStore()
		ws.agentWsID = "w1"
		rec := httptest.NewRecorder()
		wsServer(ws, false).handleDeleteAgent(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("agent with history → 409", func(t *testing.T) {
		ws := happyWsStore()
		ws.agentWsID = "w1"
		ws.delAgentErr = errAgentInUse
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteAgent(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "withdraw it instead") {
			t.Fatalf("status = %d, body %s; want 409 naming withdraw", rec.Code, rec.Body)
		}
	})
	t.Run("scheduling front desk → 409 naming the setting", func(t *testing.T) {
		ws := happyWsStore()
		ws.agentWsID = "w1"
		ws.delAgentErr = errAgentIsFrontDesk
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteAgent(rec, req(http.MethodDelete, q, "", paths))
		body := rec.Body.String()
		if rec.Code != http.StatusConflict || !strings.Contains(body, "confirmation_mode") || strings.Contains(body, "withdraw") {
			t.Fatalf("status = %d, body %s; want 409 naming confirmation_mode, not withdraw", rec.Code, body)
		}
	})
	t.Run("delete error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.agentWsID = "w1"
		ws.delAgentErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteAgent(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		ws := happyWsStore()
		ws.agentWsID = "w1"
		ws.delAgentCount = 1
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteAgent(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}
