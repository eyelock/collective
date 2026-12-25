// workspace_crud_test.go — handler tests for workspace CRUD + transfer.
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

// --- handleListWorkspaces ---------------------------------------------------

func TestHandleListWorkspaces(t *testing.T) {
	t.Run("bad collective → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{err: errors.New("x")}, workspaces: happyWsStore()}
		rec := httptest.NewRecorder()
		s.handleListWorkspaces(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing token → 401", func(t *testing.T) {
		s := wsServer(happyWsStore(), true)
		rec := httptest.NewRecorder()
		s.handleListWorkspaces(rec, httptest.NewRequest(http.MethodGet, "/v1/ws?collective_id=c0", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.listWsErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleListWorkspaces(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		ws := happyWsStore()
		ws.listWs = []WorkspaceListItem{{Workspace: Workspace{Slug: "a"}}}
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleListWorkspaces(rec, req(http.MethodGet, q, "", nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleCreateWorkspace --------------------------------------------------

func TestHandleCreateWorkspace(t *testing.T) {
	body := `{"slug":"team-x","display_name":"Team X"}`

	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateWorkspace(rec, req(http.MethodPost, q, "{bad", nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateWorkspace(rec, req(http.MethodPost, q, `{"slug":"x"}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("invalid slug → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateWorkspace(rec, req(http.MethodPost, q, `{"slug":"Bad Slug","display_name":"x"}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("already owns one → 409", func(t *testing.T) {
		ws := happyWsStore()
		ws.ownedErr = nil
		ws.ownedSlug = "existing"
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateWorkspace(rec, req(http.MethodPost, q, body, nil))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("precheck error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.ownedErr = errors.New("db down")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateWorkspace(rec, req(http.MethodPost, q, body, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("duplicate slug → 409", func(t *testing.T) {
		ws := happyWsStore()
		ws.createErr = errors.New(`duplicate key value violates unique constraint "workspaces_collective_id_slug_key"`)
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateWorkspace(rec, req(http.MethodPost, q, body, nil))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("create error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.createErr = errors.New("disk full")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleCreateWorkspace(rec, req(http.MethodPost, q, body, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleCreateWorkspace(rec, req(http.MethodPost, q, body, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleGetWorkspace -----------------------------------------------------

func TestHandleGetWorkspace(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}

	t.Run("workspace not found → 404", func(t *testing.T) {
		ws := happyWsStore()
		ws.resolveWsErr = pgx.ErrNoRows
		ws.resolveWsID = ""
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleGetWorkspace(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("load error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.loadErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleGetWorkspace(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("public workspace readable without permission", func(t *testing.T) {
		ws := happyWsStore()
		ws.loadWs = Workspace{ID: "w1", Public: true}
		rec := httptest.NewRecorder()
		wsServer(ws, false).handleGetWorkspace(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("private workspace denied → 403", func(t *testing.T) {
		ws := happyWsStore()
		ws.loadWs = Workspace{ID: "w1", Public: false}
		rec := httptest.NewRecorder()
		wsServer(ws, false).handleGetWorkspace(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("private workspace allowed → 200", func(t *testing.T) {
		ws := happyWsStore()
		ws.loadWs = Workspace{ID: "w1", Public: false}
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleGetWorkspace(rec, req(http.MethodGet, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleUpdateWorkspace --------------------------------------------------

func TestHandleUpdateWorkspace(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}

	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleUpdateWorkspace(rec, req(http.MethodPatch, q, `{"public":true}`, paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleUpdateWorkspace(rec, req(http.MethodPatch, q, "{bad", paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("no fields → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleUpdateWorkspace(rec, req(http.MethodPatch, q, `{}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("update error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.updateErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleUpdateWorkspace(rec, req(http.MethodPatch, q, `{"public":true}`, paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 and store got the clause", func(t *testing.T) {
		ws := happyWsStore()
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleUpdateWorkspace(rec, req(http.MethodPatch, q, `{"public":true}`, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ws.updatedClause != "public = $2" {
			t.Errorf("clause = %q, want public = $2", ws.updatedClause)
		}
	})
	t.Run("invalid default_engagement_level → 400, never reaches the store", func(t *testing.T) {
		ws := happyWsStore()
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleUpdateWorkspace(rec, req(http.MethodPatch, q, `{"default_engagement_level":"consultancy"}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if ws.updatedClause != "" {
			t.Errorf("store was called with clause %q, want no call", ws.updatedClause)
		}
	})
	t.Run("timezone + default_engagement_level → 200 and store got both", func(t *testing.T) {
		ws := happyWsStore()
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleUpdateWorkspace(rec, req(http.MethodPatch, q, `{"timezone":"Europe/London","default_engagement_level":"review"}`, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		want := "timezone = NULLIF($2, ''), default_engagement_level = $3"
		if ws.updatedClause != want {
			t.Errorf("clause = %q, want %q", ws.updatedClause, want)
		}
	})
}

// --- handleDeleteWorkspace --------------------------------------------------

func TestHandleDeleteWorkspace(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}

	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleDeleteWorkspace(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("activity check error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.recentErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteWorkspace(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("recent activity blocks → 409", func(t *testing.T) {
		ws := happyWsStore()
		ws.recentCount = 3
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteWorkspace(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("force bypasses activity check → 200", func(t *testing.T) {
		ws := happyWsStore()
		ws.recentCount = 3
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteWorkspace(rec, req(http.MethodDelete, q+"&force=true", "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
	t.Run("still has agents → 409 with a reason, even with force", func(t *testing.T) {
		rec := httptest.NewRecorder()
		ws := happyWsStore()
		ws.deleteErr = &workspaceInUseError{table: "agents"}
		wsServer(ws, true).handleDeleteWorkspace(rec, req(http.MethodDelete, q+"&force=true", "", paths))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "still has agents") {
			t.Fatalf("code=%d body=%s", rec.Code, rec.Body.String())
		}
	})
	t.Run("delete error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.deleteErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleDeleteWorkspace(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleDeleteWorkspace(rec, req(http.MethodDelete, q, "", paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleTransferWorkspace ------------------------------------------------

func TestHandleTransferWorkspace(t *testing.T) {
	paths := map[string]string{"slug": "team-x"}
	body := `{"new_owner_username":"bob"}`

	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), false).handleTransferWorkspace(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleTransferWorkspace(rec, req(http.MethodPost, q, "{bad", paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing new owner → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		wsServer(happyWsStore(), true).handleTransferWorkspace(rec, req(http.MethodPost, q, `{}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("new owner not found → 404", func(t *testing.T) {
		ws := happyWsStore()
		ws.partnerErr = pgx.ErrNoRows
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleTransferWorkspace(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("transfer to self → 400", func(t *testing.T) {
		ws := happyWsStore()
		ws.partnerID = vCaller
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleTransferWorkspace(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("transfer error → 500", func(t *testing.T) {
		ws := happyWsStore()
		ws.transferErr = errors.New("boom")
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleTransferWorkspace(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 and store got the args", func(t *testing.T) {
		ws := happyWsStore()
		rec := httptest.NewRecorder()
		wsServer(ws, true).handleTransferWorkspace(rec, req(http.MethodPost, q, body, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ws.transferArgs[2] != vCaller || ws.transferArgs[3] != "p-target" {
			t.Errorf("transfer args = %v", ws.transferArgs)
		}
	})
}
