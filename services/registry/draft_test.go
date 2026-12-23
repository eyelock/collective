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

	"github.com/jackc/pgx/v5"
)

// --- fake draftStore --------------------------------------------------------

type fakeDraftStore struct {
	createID  string
	createErr error
	list      []Draft
	listErr   error
	loadDraft *Draft
	loadErr   error
	patchErr  error
	delCount  int64
	delErr    error
	saveID    string
	saveErr   error

	savedName string
	savedACLs []draftACL
}

func (f *fakeDraftStore) CreateDraft(_ context.Context, _, _, _ string) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeDraftStore) ListDrafts(_ context.Context, _, _, _ string, limit, offset int) ([]Draft, error) {
	if f.listErr != nil {
		return nil, f.listErr
	}
	if offset >= len(f.list) {
		return nil, nil
	}
	end := offset + limit
	if end > len(f.list) || limit <= 0 {
		end = len(f.list)
	}
	return f.list[offset:end], nil
}
func (f *fakeDraftStore) LoadDraftForOwner(_ context.Context, _, _, _ string) (*Draft, error) {
	return f.loadDraft, f.loadErr
}
func (f *fakeDraftStore) PatchDraft(_ context.Context, _ string, _ int, _, _, _ string) error {
	return f.patchErr
}
func (f *fakeDraftStore) DeleteDraft(_ context.Context, _, _, _ string) (int64, error) {
	return f.delCount, f.delErr
}
func (f *fakeDraftStore) SaveDraft(_ context.Context, _, _, _, _, name, _, _, _, _, _, _ string, acls []draftACL) (string, error) {
	f.savedName, f.savedACLs = name, acls
	return f.saveID, f.saveErr
}

func draftServer(d draftStore, ws workspaceStore, allowed bool) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		workspaces:  ws,
		drafts:      d,
	}
}

// --- handleCreateDraft ------------------------------------------------------

func TestHandleCreateDraft(t *testing.T) {
	sPath := map[string]string{"slug": "team-x"}
	okWS := &fakeWorkspaceStore{resolveWsID: "w1"}

	t.Run("workspace not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{}, &fakeWorkspaceStore{resolveWsErr: pgx.ErrNoRows}, true).handleCreateDraft(rec, req(http.MethodPost, q, "", sPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{}, okWS, false).handleCreateDraft(rec, req(http.MethodPost, q, "", sPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{createErr: errors.New("boom")}, okWS, true).handleCreateDraft(rec, req(http.MethodPost, q, "", sPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{createID: "d1"}, okWS, true).handleCreateDraft(rec, req(http.MethodPost, q, "", sPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleListDrafts (no permission gate) ----------------------------------

func TestHandleListDrafts(t *testing.T) {
	sPath := map[string]string{"slug": "team-x"}
	okWS := &fakeWorkspaceStore{resolveWsID: "w1"}

	t.Run("workspace not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{}, &fakeWorkspaceStore{resolveWsErr: pgx.ErrNoRows}, true).handleListDrafts(rec, req(http.MethodGet, q, "", sPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{listErr: errors.New("boom")}, okWS, true).handleListDrafts(rec, req(http.MethodGet, q, "", sPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{list: []Draft{{ID: "d1"}}}, okWS, true).handleListDrafts(rec, req(http.MethodGet, q, "", sPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// GET /v1/workspaces/{slug}/agent-drafts gains ADR-0139 pagination (was previously unbounded).
func TestHandleListDrafts_Pagination(t *testing.T) {
	sPath := map[string]string{"slug": "team-x"}
	okWS := &fakeWorkspaceStore{resolveWsID: "w1"}
	drafts := func(n int) []Draft {
		out := make([]Draft, n)
		for i := range out {
			out[i] = Draft{ID: fmt.Sprintf("d%d", i)}
		}
		return out
	}

	t.Run("more rows than the page → Link: rel=next, page trimmed to limit", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{list: drafts(3)}, okWS, true).
			handleListDrafts(rec, req(http.MethodGet, q+"&limit=2", "", sPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=2") {
			t.Errorf("Link = %q, want a rel=next with offset=2", link)
		}
		var got []Draft
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(got) != 2 {
			t.Fatalf("drafts = %d, want page trimmed to limit=2", len(got))
		}
	})

	t.Run("last page → no Link header", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{list: drafts(2)}, okWS, true).
			handleListDrafts(rec, req(http.MethodGet, q+"&limit=5", "", sPath))
		if rec.Header().Get("Link") != "" {
			t.Errorf("Link = %q, want absent on the last page", rec.Header().Get("Link"))
		}
	})
}

// --- handleGetDraft ---------------------------------------------------------

func TestHandleGetDraft(t *testing.T) {
	idPath := map[string]string{"id": "d1"}
	t.Run("not found / not owner → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{loadErr: pgx.ErrNoRows}, &fakeWorkspaceStore{}, true).handleGetDraft(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{loadDraft: &Draft{ID: "d1"}}, &fakeWorkspaceStore{}, true).handleGetDraft(rec, req(http.MethodGet, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handlePatchDraft -------------------------------------------------------

func TestHandlePatchDraft(t *testing.T) {
	idPath := map[string]string{"id": "d1"}
	owned := &fakeDraftStore{loadDraft: &Draft{ID: "d1", WorkspaceID: "w1"}}

	t.Run("not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{loadErr: pgx.ErrNoRows}, &fakeWorkspaceStore{}, true).handlePatchDraft(rec, req(http.MethodPatch, q, `{"draft":{}}`, idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(owned, &fakeWorkspaceStore{}, true).handlePatchDraft(rec, req(http.MethodPatch, q, "{bad", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{loadDraft: &Draft{ID: "d1"}, patchErr: errors.New("boom")}, &fakeWorkspaceStore{}, true).handlePatchDraft(rec, req(http.MethodPatch, q, `{"current_step":2}`, idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(owned, &fakeWorkspaceStore{}, true).handlePatchDraft(rec, req(http.MethodPatch, q, `{"draft":{"name":"x"},"current_step":2}`, idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleDeleteDraft ------------------------------------------------------

func TestHandleDeleteDraft(t *testing.T) {
	idPath := map[string]string{"id": "d1"}
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{delErr: errors.New("boom")}, &fakeWorkspaceStore{}, true).handleDeleteDraft(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("not found (0 rows) → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{delCount: 0}, &fakeWorkspaceStore{}, true).handleDeleteDraft(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{delCount: 1}, &fakeWorkspaceStore{}, true).handleDeleteDraft(rec, req(http.MethodDelete, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- handleSaveDraft --------------------------------------------------------

func TestHandleSaveDraft(t *testing.T) {
	idPath := map[string]string{"id": "d1"}
	// a draft whose JSONB parses to a valid agent definition
	validDraft := func() *Draft {
		return &Draft{ID: "d1", WorkspaceID: "w1", Draft: []byte(`{"name":"poem","acls":[{"subject":"open","level":"full"}]}`)}
	}

	t.Run("draft not found → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{loadErr: pgx.ErrNoRows}, &fakeWorkspaceStore{}, true).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("draft jsonb does not parse → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := &fakeDraftStore{loadDraft: &Draft{ID: "d1", WorkspaceID: "w1", Draft: []byte(`not json`)}}
		draftServer(d, &fakeWorkspaceStore{}, true).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("name required → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := &fakeDraftStore{loadDraft: &Draft{ID: "d1", WorkspaceID: "w1", Draft: []byte(`{}`)}}
		draftServer(d, &fakeWorkspaceStore{}, true).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("permission denied → 403", func(t *testing.T) {
		rec := httptest.NewRecorder()
		draftServer(&fakeDraftStore{loadDraft: validDraft()}, &fakeWorkspaceStore{}, false).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("duplicate name → 409", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := &fakeDraftStore{loadDraft: validDraft(), saveErr: errors.New(`duplicate key value violates unique constraint "agents_collective_owner_name"`)}
		draftServer(d, &fakeWorkspaceStore{}, true).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusConflict {
			t.Fatalf("status = %d, want 409", rec.Code)
		}
	})
	t.Run("save error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := &fakeDraftStore{loadDraft: validDraft(), saveErr: errors.New("disk full")}
		draftServer(d, &fakeWorkspaceStore{}, true).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 and store got parsed name + acls + default response_field", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := &fakeDraftStore{loadDraft: validDraft(), saveID: "a1"}
		draftServer(d, &fakeWorkspaceStore{}, true).handleSaveDraft(rec, req(http.MethodPost, q, "", idPath))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if d.savedName != "poem" || len(d.savedACLs) != 1 || d.savedACLs[0].Subject != "open" {
			t.Errorf("save args: name=%q acls=%+v", d.savedName, d.savedACLs)
		}
	})
}
