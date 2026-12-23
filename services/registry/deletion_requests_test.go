package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"
)

// reqNoCollective builds a request with no collective in context (triggers 400).
func reqNoCollective(method string) *http.Request {
	return httptest.NewRequest(method, "/v1/x", nil)
}

// reqNoCaller builds a request with collective slug but no partner ID (triggers 401).
func reqNoCaller(method string) *http.Request {
	r := httptest.NewRequest(method, "/v1/x?collective_id=c0", nil)
	ctx := context.WithValue(r.Context(), ctxKeyCollectiveSlug, "c0")
	return r.WithContext(ctx)
}

// --- fake store -----------------------------------------------------------

type fakeDeletionStore struct {
	createID    string
	createErr   error
	list        []DeletionRequest
	listErr     error
	claimID     string
	claimCID    string
	claimPID    string
	claimErr    error
	purgeN      int
	purgeErr    error
	purgedCID   string
	purgedPID   string
	completedID string
	completedN  int
	completeErr error
	failedID    string
	failedMsg   string
	failErr     error
}

func (f *fakeDeletionStore) Create(_ context.Context, _, _, _ string) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeDeletionStore) List(_ context.Context, _, _ string) ([]DeletionRequest, error) {
	return f.list, f.listErr
}
func (f *fakeDeletionStore) ClaimPending(_ context.Context) (string, string, string, error) {
	return f.claimID, f.claimCID, f.claimPID, f.claimErr
}
func (f *fakeDeletionStore) Purge(_ context.Context, cid, pid string) (int, error) {
	f.purgedCID = cid
	f.purgedPID = pid
	return f.purgeN, f.purgeErr
}
func (f *fakeDeletionStore) MarkCompleted(_ context.Context, id string, n int) error {
	f.completedID = id
	f.completedN = n
	return f.completeErr
}
func (f *fakeDeletionStore) MarkFailed(_ context.Context, id, msg string) error {
	f.failedID = id
	f.failedMsg = msg
	return f.failErr
}

func deletionServer(store deletionStore) *server {
	return &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: "c-uuid"},
		workspaces:  &fakeWorkspaceStore{partnerID: vCaller},
		deletions:   store,
	}
}

// --- handleCreateDeletionRequest ------------------------------------------

func TestHandleCreateDeletionRequest(t *testing.T) {
	t.Run("400 bad collective", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{err: errors.New("unknown collective")},
			workspaces:  happyWsStore(),
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		// Verified slug that the resolver rejects (e.g. a deleted tenant) → 400.
		s.handleCreateDeletionRequest(rec, withSlug(reqNoCollective(http.MethodPost), "bogus"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("401 no caller", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{id: "c-uuid"},
			workspaces:  happyWsStore(),
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		s.handleCreateDeletionRequest(rec, reqNoCaller(http.MethodPost))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code = %d, want 401", rec.Code)
		}
	})

	t.Run("202 self request", func(t *testing.T) {
		store := &fakeDeletionStore{createID: "req-1"}
		rec := httptest.NewRecorder()
		deletionServer(store).handleCreateDeletionRequest(rec,
			req(http.MethodPost, q, `{"scope":"interaction_history"}`, map[string]string{"username": "sam"}))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202", rec.Code)
		}
	})

	t.Run("202 empty body defaults to interaction_history", func(t *testing.T) {
		store := &fakeDeletionStore{createID: "req-2"}
		rec := httptest.NewRecorder()
		deletionServer(store).handleCreateDeletionRequest(rec,
			req(http.MethodPost, q, `{}`, map[string]string{"username": "sam"}))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202", rec.Code)
		}
	})

	t.Run("400 unknown scope", func(t *testing.T) {
		store := &fakeDeletionStore{}
		rec := httptest.NewRecorder()
		deletionServer(store).handleCreateDeletionRequest(rec,
			req(http.MethodPost, q, `{"scope":"everything"}`, map[string]string{"username": "sam"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("403 other partner's data", func(t *testing.T) {
		// workspaces returns a partnerID different from vCaller
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{id: "c-uuid"},
			workspaces:  &fakeWorkspaceStore{partnerID: "other-partner"},
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		s.handleCreateDeletionRequest(rec,
			req(http.MethodPost, q, `{"scope":"interaction_history"}`, map[string]string{"username": "kai"}))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
	})

	t.Run("404 unknown partner", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{id: "c-uuid"},
			workspaces:  &fakeWorkspaceStore{partnerErr: pgx.ErrNoRows},
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		s.handleCreateDeletionRequest(rec,
			req(http.MethodPost, q, `{"scope":"interaction_history"}`, map[string]string{"username": "ghost"}))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})

	t.Run("500 store error", func(t *testing.T) {
		store := &fakeDeletionStore{createErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		deletionServer(store).handleCreateDeletionRequest(rec,
			req(http.MethodPost, q, `{"scope":"interaction_history"}`, map[string]string{"username": "sam"}))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
}

// --- handleListDeletionRequests -------------------------------------------

func TestHandleListDeletionRequests(t *testing.T) {
	t.Run("400 bad collective", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{err: errors.New("unknown collective")},
			workspaces:  happyWsStore(),
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		// Verified slug that the resolver rejects (e.g. a deleted tenant) → 400.
		s.handleListDeletionRequests(rec, withSlug(reqNoCollective(http.MethodGet), "bogus"))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("code = %d, want 400", rec.Code)
		}
	})

	t.Run("401 no caller", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{id: "c-uuid"},
			workspaces:  happyWsStore(),
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		s.handleListDeletionRequests(rec, reqNoCaller(http.MethodGet))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code = %d, want 401", rec.Code)
		}
	})

	t.Run("200 empty list", func(t *testing.T) {
		store := &fakeDeletionStore{list: []DeletionRequest{}}
		rec := httptest.NewRecorder()
		deletionServer(store).handleListDeletionRequests(rec,
			req(http.MethodGet, q, "", map[string]string{"username": "sam"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200", rec.Code)
		}
	})

	t.Run("403 other partner's list", func(t *testing.T) {
		s := &server{
			logger:      discardLogger(),
			collectives: fakeResolver{id: "c-uuid"},
			workspaces:  &fakeWorkspaceStore{partnerID: "other-partner"},
			deletions:   &fakeDeletionStore{},
		}
		rec := httptest.NewRecorder()
		s.handleListDeletionRequests(rec,
			req(http.MethodGet, q, "", map[string]string{"username": "kai"}))
		if rec.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", rec.Code)
		}
	})

	t.Run("500 store error", func(t *testing.T) {
		store := &fakeDeletionStore{listErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		deletionServer(store).handleListDeletionRequests(rec,
			req(http.MethodGet, q, "", map[string]string{"username": "sam"}))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})
}

// --- processPendingDeletion -----------------------------------------------

func TestProcessPendingDeletion_NoPending(t *testing.T) {
	// When ClaimPending returns ErrNoRows there is nothing to do.
	store := &fakeDeletionStore{claimErr: pgx.ErrNoRows}
	processPendingDeletion(context.Background(), store, discardLogger())
	if store.completedID != "" || store.failedID != "" {
		t.Error("nothing should be marked when there is no pending request")
	}
}

func TestProcessPendingDeletion_Success(t *testing.T) {
	// A claimed request runs the purge for the claimed (cid, partner) and
	// records the interaction count as the receipt.
	store := &fakeDeletionStore{claimID: "req-1", claimCID: "c-uuid", claimPID: "p-uuid", purgeN: 3}
	processPendingDeletion(context.Background(), store, discardLogger())
	if store.purgedCID != "c-uuid" || store.purgedPID != "p-uuid" {
		t.Errorf("purge ran for (%q, %q), want (c-uuid, p-uuid)", store.purgedCID, store.purgedPID)
	}
	if store.completedID != "req-1" || store.completedN != 3 {
		t.Errorf("completed = (%q, %d), want (req-1, 3)", store.completedID, store.completedN)
	}
	if store.failedID != "" {
		t.Error("nothing should be marked failed on success")
	}
}

func TestProcessPendingDeletion_PurgeFails(t *testing.T) {
	// A purge error marks the request failed with the error message — never
	// completed, so the Partner sees an honest receipt.
	store := &fakeDeletionStore{claimID: "req-2", claimCID: "c-uuid", claimPID: "p-uuid",
		purgeErr: errors.New("delete interactions: db down")}
	processPendingDeletion(context.Background(), store, discardLogger())
	if store.failedID != "req-2" || store.failedMsg != "delete interactions: db down" {
		t.Errorf("failed = (%q, %q), want (req-2, the purge error)", store.failedID, store.failedMsg)
	}
	if store.completedID != "" {
		t.Error("a failed purge must not be marked completed")
	}
}
