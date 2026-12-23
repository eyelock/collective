package notifications

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// --- fake Store --------------------------------------------------------------

type fakeStore struct {
	subjectWithUnseen string
	list              []View
	listErr           error
	gotIncludeSeen    bool
	seenAffected      int64
	seenErr           error
	allAffected       int64
	allErr            error
}

func (f *fakeStore) ListNotifications(_ context.Context, _, _ string, includeSeen bool, _, _ int) ([]View, error) {
	f.gotIncludeSeen = includeSeen
	return f.list, f.listErr
}
func (f *fakeStore) MarkSeen(_ context.Context, _, _, _ string) (int64, error) {
	return f.seenAffected, f.seenErr
}
func (f *fakeStore) MarkSeenBySubject(_ context.Context, _, subjectID, _ string) (int64, error) {
	if subjectID == f.subjectWithUnseen {
		return 1, nil
	}
	return 0, nil
}

func (f *fakeStore) MarkAllSeen(_ context.Context, _, _ string) (int64, error) {
	return f.allAffected, f.allErr
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

type fakeResolver struct{ err error }

func (f fakeResolver) Resolve(_ context.Context, _ string) (string, error) { return "", f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testDeps(store Store) *Deps {
	return &Deps{Logger: discardLogger(), Collectives: happyResolver{}, Store: store}
}

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"
const vUUID = "22222222-2222-2222-2222-222222222222"

func ctxReq(method, target, body, partnerID, collectiveSlug string, paths map[string]string) *http.Request {
	r := httptest.NewRequest(method, target, nil)
	_ = body
	ctx := authctx.WithIdentity(r.Context(), partnerID, collectiveSlug, "", "")
	for k, v := range paths {
		r.SetPathValue(k, v)
	}
	return r.WithContext(ctx)
}

// --- HandleList ----------------------------------------------------------

func TestHandleList(t *testing.T) {
	t.Run("no caller identity → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleList(rec, ctxReq(http.MethodGet, "/v1/notifications", "", "", vSlug, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("unknown collective")}
		d.HandleList(rec, ctxReq(http.MethodGet, "/v1/notifications", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{listErr: errors.New("boom")}).
			HandleList(rec, ctxReq(http.MethodGet, "/v1/notifications", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with bare array, no Link on last page", func(t *testing.T) {
		rec := httptest.NewRecorder()
		store := &fakeStore{list: []View{{ID: "n1", Type: "question_asked"}}}
		testDeps(store).
			HandleList(rec, ctxReq(http.MethodGet, "/v1/notifications", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		// ADR-0139: body is a bare array, not a {caller, notifications, …} wrapper.
		var body []View
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(body) != 1 || body[0].ID != "n1" {
			t.Errorf("unexpected body: %s", rec.Body.String())
		}
		if rec.Header().Get("Link") != "" {
			t.Errorf("last page must not advertise a next link, got %q", rec.Header().Get("Link"))
		}
		if store.gotIncludeSeen {
			t.Error("default request should request unseen-only (includeSeen=false)")
		}
	})
	t.Run("more rows than limit → Link rel=next advertises next offset", func(t *testing.T) {
		rec := httptest.NewRecorder()
		// limit=1 with 2 rows: handler fetches limit+1, trims to 1, sets the link.
		store := &fakeStore{list: []View{{ID: "n1"}, {ID: "n2"}}}
		testDeps(store).
			HandleList(rec, ctxReq(http.MethodGet, "/v1/notifications?limit=1", "", vCaller, vSlug, nil))
		var body []View
		if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if len(body) != 1 {
			t.Fatalf("body should be trimmed to limit=1, got %d", len(body))
		}
		link := rec.Header().Get("Link")
		if !strings.Contains(link, `rel="next"`) || !strings.Contains(link, "offset=1") || !strings.Contains(link, "limit=1") {
			t.Errorf("Link header = %q, want rel=next with limit=1&offset=1", link)
		}
	})
	t.Run("?include_seen=true threads through to store", func(t *testing.T) {
		rec := httptest.NewRecorder()
		store := &fakeStore{}
		testDeps(store).
			HandleList(rec, ctxReq(http.MethodGet, "/v1/notifications?include_seen=true", "", vCaller, vSlug, nil))
		if !store.gotIncludeSeen {
			t.Error("include_seen=true should pass includeSeen=true to the store")
		}
	})
}

// --- HandleMarkSeenBySubject -------------------------------------------------

func TestHandleMarkSeenBySubject(t *testing.T) {
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		d.HandleMarkSeenBySubject(rec, ctxReq(http.MethodPost, "/v1/notifications/subject/s/seen", "", vCaller, vSlug, map[string]string{"subject_id": "conv-1"}))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("empty subject id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleMarkSeenBySubject(rec, ctxReq(http.MethodPost, "/v1/notifications/subject/s/seen", "", vCaller, vSlug, map[string]string{"subject_id": ""}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("oversized subject id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		long := strings.Repeat("x", 201)
		testDeps(&fakeStore{}).
			HandleMarkSeenBySubject(rec, ctxReq(http.MethodPost, "/v1/notifications/subject/s/seen", "", vCaller, vSlug, map[string]string{"subject_id": long}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("unseen notifications for subject → 200 marked=1", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{subjectWithUnseen: "conv-1"}).
			HandleMarkSeenBySubject(rec, ctxReq(http.MethodPost, "/v1/notifications/subject/s/seen", "", vCaller, vSlug, map[string]string{"subject_id": "conv-1"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"marked":1`) {
			t.Fatalf("body = %s, want marked:1", rec.Body.String())
		}
	})
	t.Run("nothing unseen → 200 marked=0 (idempotent)", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleMarkSeenBySubject(rec, ctxReq(http.MethodPost, "/v1/notifications/subject/s/seen", "", vCaller, vSlug, map[string]string{"subject_id": "conv-2"}))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), `"marked":0`) {
			t.Fatalf("body = %s, want marked:0", rec.Body.String())
		}
	})
}

// --- HandleMarkSeen -----------------------------------------------------------

func TestHandleMarkSeen(t *testing.T) {
	path := map[string]string{"id": vUUID}

	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		d.HandleMarkSeen(rec, ctxReq(http.MethodPost, "/v1/notifications/x/seen", "", vCaller, vSlug, path))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("invalid notification id → 400", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{}).
			HandleMarkSeen(rec, ctxReq(http.MethodPost, "/v1/notifications/x/seen", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"}))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{seenErr: errors.New("boom")}).
			HandleMarkSeen(rec, ctxReq(http.MethodPost, "/v1/notifications/x/seen", "", vCaller, vSlug, path))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("not found / not theirs / already seen → 404", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{seenAffected: 0}).
			HandleMarkSeen(rec, ctxReq(http.MethodPost, "/v1/notifications/x/seen", "", vCaller, vSlug, path))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
	t.Run("success → 200", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{seenAffected: 1}).
			HandleMarkSeen(rec, ctxReq(http.MethodPost, "/v1/notifications/x/seen", "", vCaller, vSlug, path))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
	})
}

// --- HandleMarkAllSeen ---------------------------------------------------------

func TestHandleMarkAllSeen(t *testing.T) {
	t.Run("collective resolve fails → 401", func(t *testing.T) {
		rec := httptest.NewRecorder()
		d := testDeps(&fakeStore{})
		d.Collectives = fakeResolver{err: errors.New("x")}
		d.HandleMarkAllSeen(rec, ctxReq(http.MethodPut, "/v1/notifications/seen", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
	t.Run("store error → 500", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{allErr: errors.New("boom")}).
			HandleMarkAllSeen(rec, ctxReq(http.MethodPut, "/v1/notifications/seen", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
	t.Run("success → 200 with marked_seen count", func(t *testing.T) {
		rec := httptest.NewRecorder()
		testDeps(&fakeStore{allAffected: 3}).
			HandleMarkAllSeen(rec, ctxReq(http.MethodPut, "/v1/notifications/seen", "", vCaller, vSlug, nil))
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var body struct {
			MarkedSeen int64 `json:"marked_seen"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if body.MarkedSeen != 3 {
			t.Errorf("marked_seen = %d, want 3", body.MarkedSeen)
		}
	})
}
