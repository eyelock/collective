package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeForumAdminStore struct {
	createErr    error
	created      *forumInsert
	bindAffected int64
	bindErr      error

	ownerCreatedBy string
	ownerArchived  bool
	ownerFound     bool
	ownerErr       error
	archivedID     string
	archivedBy     string
	archiveErr     error
}

func (f *fakeForumAdminStore) CreateForum(_ context.Context, in forumInsert) error {
	f.created = &in
	return f.createErr
}
func (f *fakeForumAdminStore) ForumOwnership(_ context.Context, _, _ string) (string, bool, bool, error) {
	return f.ownerCreatedBy, f.ownerArchived, f.ownerFound, f.ownerErr
}
func (f *fakeForumAdminStore) ArchiveForum(_ context.Context, _, forumID, archivedBy string) error {
	f.archivedID, f.archivedBy = forumID, archivedBy
	return f.archiveErr
}
func (f *fakeForumAdminStore) BindForumSlack(_ context.Context, _, _, _ string) (int64, error) {
	return f.bindAffected, f.bindErr
}

func forumAdminServer(fs forumAdminStore, allowed bool) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		rbac:        &fakeRBAC{hasAllowed: allowed},
		forums:      fs,
	}
}

const fForumID = "f0000000-0000-0000-0000-000000000001"

func TestHandleCreateForum(t *testing.T) {
	const q = "/v1/forums?collective_id=c0"

	t.Run("bad collective → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{err: errors.New("x")}, rbac: &fakeRBAC{}, forums: &fakeForumAdminStore{}}
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, req(http.MethodPost, q, `{"slug":"eng","name":"Engineering"}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing caller → 401", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, true)
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, httptest.NewRequest(http.MethodPost, q, strings.NewReader(`{"slug":"eng","name":"Engineering"}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, true)
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, req(http.MethodPost, q, `not-json`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("denied without channel:create → 403", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, false)
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, req(http.MethodPost, q, `{"slug":"eng","name":"Engineering"}`, nil))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("missing slug/name → 400", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, true)
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, req(http.MethodPost, q, `{"name":""}`, nil))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{createErr: errors.New("db")}, true)
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, req(http.MethodPost, q, `{"slug":"eng","name":"Engineering"}`, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 + records collective-scoped insert", func(t *testing.T) {
		fs := &fakeForumAdminStore{}
		s := forumAdminServer(fs, true)
		rec := httptest.NewRecorder()
		s.handleCreateForum(rec, req(http.MethodPost, q, `{"slug":"eng","name":"Engineering","description":"d"}`, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if fs.created == nil || fs.created.Slug != "eng" || fs.created.ScopeType != "collective" || fs.created.CreatedBy != vCaller {
			t.Errorf("CreateForum args wrong: %+v", fs.created)
		}
	})
}

func TestHandleBindForumSlack(t *testing.T) {
	q := "/v1/forums/" + fForumID + "/slack-bind?collective_id=c0"
	paths := map[string]string{"id": fForumID}

	t.Run("bad collective → 400", func(t *testing.T) {
		s := &server{logger: discardLogger(), collectives: fakeResolver{err: errors.New("x")}, rbac: &fakeRBAC{}, forums: &fakeForumAdminStore{}}
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, q, `{"slack_channel_id":"C1"}`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("missing caller → 401", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, true)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, httptest.NewRequest(http.MethodPost, q, strings.NewReader(`{"slack_channel_id":"C1"}`)))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid JSON → 400", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, true)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, q, `not-json`, paths))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{bindErr: errors.New("db")}, true)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, q, `{"slack_channel_id":"C1"}`, paths))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("denied without channel:manage → 403", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, false)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, q, `{"slack_channel_id":"C123"}`, paths))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
	t.Run("bad forum id → 400", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{}, true)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, "/v1/forums/nope/slack-bind?collective_id=c0", `{"slack_channel_id":"C1"}`, map[string]string{"id": "nope"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("no such forum → 404", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{bindAffected: 0}, true)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, q, `{"slack_channel_id":"C1"}`, paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{bindAffected: 1}, true)
		rec := httptest.NewRecorder()
		s.handleBindForumSlack(rec, req(http.MethodPost, q, `{"slack_channel_id":"C1"}`, paths))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleArchiveForum(t *testing.T) {
	q := "/v1/forums/" + fForumID + "/archive?collective_id=c0"
	paths := map[string]string{"id": fForumID}

	t.Run("channel.owner grant at the forum's scope allows archive", func(t *testing.T) {
		fs := &fakeForumAdminStore{ownerFound: true}
		s := forumAdminServer(fs, false)
		// channel:manage held ONLY at the forum's channel scope — the grant
		// CreateForum mints for the creator. Collective scope stays denied.
		s.rbac = &fakeRBAC{hasFn: func(perm, scopeType, scopeID string) (bool, error) {
			return perm == "channel:manage" && scopeType == ScopeChannel && scopeID == fForumID, nil
		}}
		rec := httptest.NewRecorder()
		s.handleArchiveForum(rec, req(http.MethodPost, q, "", paths))
		if rec.Code != http.StatusOK || fs.archivedID != fForumID || fs.archivedBy != vCaller {
			t.Fatalf("owner archive: code=%d archived=%q by=%q", rec.Code, fs.archivedID, fs.archivedBy)
		}
	})
	t.Run("no channel:manage at either scope → 403", func(t *testing.T) {
		fs := &fakeForumAdminStore{ownerFound: true}
		s := forumAdminServer(fs, false)
		rec := httptest.NewRecorder()
		s.handleArchiveForum(rec, req(http.MethodPost, q, "", paths))
		if rec.Code != http.StatusForbidden || fs.archivedID != "" {
			t.Fatalf("non-creator: code=%d archived=%q", rec.Code, fs.archivedID)
		}
	})
	t.Run("collective-scope channel:manage (admin) archives any forum", func(t *testing.T) {
		fs := &fakeForumAdminStore{ownerFound: true}
		s := forumAdminServer(fs, true)
		rec := httptest.NewRecorder()
		s.handleArchiveForum(rec, req(http.MethodPost, q, "", paths))
		if rec.Code != http.StatusOK || fs.archivedID != fForumID {
			t.Fatalf("admin archive: code=%d archived=%q", rec.Code, fs.archivedID)
		}
	})
	t.Run("unknown forum → 404", func(t *testing.T) {
		s := forumAdminServer(&fakeForumAdminStore{ownerFound: false}, true)
		rec := httptest.NewRecorder()
		s.handleArchiveForum(rec, req(http.MethodPost, q, "", paths))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("already archived → idempotent ok, no second stamp", func(t *testing.T) {
		fs := &fakeForumAdminStore{ownerArchived: true, ownerFound: true}
		s := forumAdminServer(fs, true)
		rec := httptest.NewRecorder()
		s.handleArchiveForum(rec, req(http.MethodPost, q, "", paths))
		if rec.Code != http.StatusOK || fs.archivedID != "" {
			t.Fatalf("idempotent archive: code=%d archived=%q", rec.Code, fs.archivedID)
		}
	})
}
