package dataexport

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/authctx"
)

// ---- fakes ------------------------------------------------------------------

const vCaller = "11111111-1111-1111-1111-111111111111"
const vSlug = "c0"
const otherPartner = "99999999-9999-9999-9999-999999999999"

type fakeStore struct {
	createID  string
	createErr error

	list    []Request
	listErr error

	claimID, claimCID, claimPID string
	claimErr                    error

	// getForDownload records what it was called with so tenant-isolation
	// tests can assert the caller's own id — never a client-supplied one —
	// gated the lookup.
	getCalledID, getCalledPartner string
	getArchive                    Archive
	getOK                         bool
	getErr                        error

	completedID   string
	completedArch []byte
	completeErr   error

	failedID  string
	failedMsg string
	failErr   error

	cleanupN   int
	cleanupErr error

	// gatherCalls records (domain, cid, partnerID) for every Gather* call —
	// the spot-check that the worker only ever asks for the job's own partner.
	gatherCalls []struct{ domain, cid, partnerID string }
	gatherErr   map[string]error

	notifyCID, notifyPartner, notifyPreview string
	notifyErr                               error
}

func (f *fakeStore) Create(_ context.Context, _, _ string) (string, error) {
	return f.createID, f.createErr
}
func (f *fakeStore) List(_ context.Context, _, _ string) ([]Request, error) {
	return f.list, f.listErr
}
func (f *fakeStore) ClaimPending(_ context.Context) (string, string, string, error) {
	return f.claimID, f.claimCID, f.claimPID, f.claimErr
}
func (f *fakeStore) GetForDownload(_ context.Context, id, partnerID string) (Archive, bool, error) {
	f.getCalledID = id
	f.getCalledPartner = partnerID
	return f.getArchive, f.getOK, f.getErr
}
func (f *fakeStore) MarkCompleted(_ context.Context, id string, archive []byte, _ time.Time) error {
	f.completedID = id
	f.completedArch = archive
	return f.completeErr
}
func (f *fakeStore) MarkFailed(_ context.Context, id, msg string) error {
	f.failedID = id
	f.failedMsg = msg
	return f.failErr
}
func (f *fakeStore) CleanupExpired(_ context.Context) (int, error) {
	return f.cleanupN, f.cleanupErr
}

func (f *fakeStore) record(domain, cid, partnerID string) error {
	f.gatherCalls = append(f.gatherCalls, struct{ domain, cid, partnerID string }{domain, cid, partnerID})
	if f.gatherErr != nil {
		if err, ok := f.gatherErr[domain]; ok {
			return err
		}
	}
	return nil
}

func (f *fakeStore) GatherInteractions(_ context.Context, cid, partnerID string) (json.RawMessage, error) {
	if err := f.record("interactions.json", cid, partnerID); err != nil {
		return nil, err
	}
	return json.RawMessage(`{"interactions":[]}`), nil
}
func (f *fakeStore) GatherProfile(_ context.Context, cid, partnerID string) (json.RawMessage, error) {
	if err := f.record("profile.json", cid, partnerID); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}
func (f *fakeStore) GatherUsage(_ context.Context, cid, partnerID string) (json.RawMessage, error) {
	if err := f.record("usage.json", cid, partnerID); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}
func (f *fakeStore) GatherConsents(_ context.Context, cid, partnerID string) (json.RawMessage, error) {
	if err := f.record("consents.json", cid, partnerID); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}
func (f *fakeStore) GatherACLHistory(_ context.Context, cid, partnerID string) (json.RawMessage, error) {
	if err := f.record("acl_history.json", cid, partnerID); err != nil {
		return nil, err
	}
	return json.RawMessage(`{}`), nil
}
func (f *fakeStore) NotifyExportReady(_ context.Context, cid, partnerID, preview string) error {
	f.notifyCID, f.notifyPartner, f.notifyPreview = cid, partnerID, preview
	return f.notifyErr
}

type fakeEnqueuer struct {
	enqueued []Args
	err      error
}

func (f *fakeEnqueuer) EnqueueExport(_ context.Context, a Args) error {
	f.enqueued = append(f.enqueued, a)
	return f.err
}

type happyResolver struct{}

func (happyResolver) Resolve(_ context.Context, _ string) (string, error) { return "c-uuid", nil }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testDeps(store Store, jobs Enqueuer) *Deps {
	return &Deps{Logger: discardLogger(), Collectives: happyResolver{}, Store: store, Jobs: jobs}
}

func exportReq(method, path, body string) *http.Request {
	r := httptest.NewRequest(method, path, nil)
	_ = body
	return r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", ""))
}

// ---- HandleCreateDataExport --------------------------------------------------

func TestHandleCreateDataExport(t *testing.T) {
	t.Run("202 queues for the authenticated caller", func(t *testing.T) {
		store := &fakeStore{createID: "req-1"}
		jobs := &fakeEnqueuer{}
		rec := httptest.NewRecorder()
		testDeps(store, jobs).HandleCreateDataExport(rec, exportReq(http.MethodPost, "/v1/me/data-export", ""))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("code = %d, want 202: %s", rec.Code, rec.Body.String())
		}
		if len(jobs.enqueued) != 1 || jobs.enqueued[0].PartnerID != vCaller {
			t.Fatalf("enqueued job partner = %+v, want PartnerID=%s", jobs.enqueued, vCaller)
		}
	})

	t.Run("401 no caller identity", func(t *testing.T) {
		store := &fakeStore{createID: "req-1"}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/me/data-export", nil)
		testDeps(store, &fakeEnqueuer{}).HandleCreateDataExport(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code = %d, want 401", rec.Code)
		}
	})

	t.Run("500 store error", func(t *testing.T) {
		store := &fakeStore{createErr: errors.New("db down")}
		rec := httptest.NewRecorder()
		testDeps(store, &fakeEnqueuer{}).HandleCreateDataExport(rec, exportReq(http.MethodPost, "/v1/me/data-export", ""))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
	})

	t.Run("500 enqueue failure marks the row failed", func(t *testing.T) {
		store := &fakeStore{createID: "req-1"}
		jobs := &fakeEnqueuer{err: errors.New("river down")}
		rec := httptest.NewRecorder()
		testDeps(store, jobs).HandleCreateDataExport(rec, exportReq(http.MethodPost, "/v1/me/data-export", ""))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("code = %d, want 500", rec.Code)
		}
		if store.failedID != "req-1" {
			t.Errorf("failedID = %q, want req-1", store.failedID)
		}
	})
}

// ---- HandleListDataExports ---------------------------------------------------

func TestHandleListDataExports(t *testing.T) {
	store := &fakeStore{list: []Request{{ID: "req-1", Status: "completed"}}}
	rec := httptest.NewRecorder()
	testDeps(store, &fakeEnqueuer{}).HandleListDataExports(rec, exportReq(http.MethodGet, "/v1/me/data-export", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d, want 200", rec.Code)
	}
}

// ---- HandleDownloadDataExport: the tenant-isolation test ---------------------

// TestHandleDownloadDataExport_TenantIsolation is the security-critical test
// (#326 brief): Partner A requests an export; Partner B must NOT be able to
// retrieve A's export via the download endpoint, even presenting A's real
// token. The fake store's GetForDownload is the same seam the real pgx store
// implements with `WHERE id = $1 AND partner_id = $2` — this test proves the
// HANDLER always passes the AUTHENTICATED caller's id as the ownership check,
// never anything from the URL/body, so a mismatched (token, caller) pair can
// never be satisfied no matter what the store does with it.
func TestHandleDownloadDataExport_TenantIsolation(t *testing.T) {
	t.Run("owner can download their own export", func(t *testing.T) {
		store := &fakeStore{getOK: true, getArchive: Archive{Bytes: []byte("PK\x03\x04zip"), Filename: "collective-data-export.zip"}}
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v1/me/data-export/tok-a/download", nil)
		r.SetPathValue("token", "tok-a")
		req := r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", ""))
		testDeps(store, &fakeEnqueuer{}).HandleDownloadDataExport(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("code = %d, want 200: %s", rec.Code, rec.Body.String())
		}
		if store.getCalledID != "tok-a" || store.getCalledPartner != vCaller {
			t.Fatalf("GetForDownload called with (%q,%q), want (tok-a,%s)", store.getCalledID, store.getCalledPartner, vCaller)
		}
	})

	t.Run("a different partner presenting A's real token is rejected", func(t *testing.T) {
		// The store is the real ownership gate: a lookup for A's token under B's
		// id finds nothing (ok=false) — exactly what the pgx WHERE clause does
		// when partner_id doesn't match the row.
		store := &fakeStore{getOK: false}
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v1/me/data-export/tok-a/download", nil)
		r.SetPathValue("token", "tok-a")
		req := r.WithContext(authctx.WithIdentity(r.Context(), otherPartner, vSlug, "", ""))
		testDeps(store, &fakeEnqueuer{}).HandleDownloadDataExport(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404 (not 403 — existence must not leak)", rec.Code)
		}
		// Critically: the handler asked the store using B's own id, not A's.
		if store.getCalledPartner != otherPartner {
			t.Fatalf("GetForDownload was asked with partner %q, want the AUTHENTICATED caller %q", store.getCalledPartner, otherPartner)
		}
	})

	t.Run("unknown token", func(t *testing.T) {
		store := &fakeStore{getOK: false}
		rec := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, "/v1/me/data-export/bogus/download", nil)
		r.SetPathValue("token", "bogus")
		req := r.WithContext(authctx.WithIdentity(r.Context(), vCaller, vSlug, "", ""))
		testDeps(store, &fakeEnqueuer{}).HandleDownloadDataExport(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("code = %d, want 404", rec.Code)
		}
	})

	t.Run("401 no caller identity", func(t *testing.T) {
		store := &fakeStore{getOK: true}
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/v1/me/data-export/tok-a/download", nil)
		req.SetPathValue("token", "tok-a")
		testDeps(store, &fakeEnqueuer{}).HandleDownloadDataExport(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("code = %d, want 401", rec.Code)
		}
	})
}

// ---- RunDataExport: per-domain scoping ---------------------------------------

// TestRunDataExport_ScopesEveryDomainToTheJobsPartner spot-checks (per the
// #326 brief) that the worker calls every domain gather — including
// interactions and ACL history — with exactly the job's own partner id, never
// a value from anywhere else.
func TestRunDataExport_ScopesEveryDomainToTheJobsPartner(t *testing.T) {
	store := &fakeStore{}
	d := testDeps(store, &fakeEnqueuer{})
	args := Args{RequestID: "req-1", CollectiveID: "c-uuid", PartnerID: vCaller}
	if err := d.RunDataExport(context.Background(), args); err != nil {
		t.Fatalf("RunDataExport error: %v", err)
	}
	wantDomains := map[string]bool{
		"interactions.json": false, "profile.json": false, "usage.json": false,
		"consents.json": false, "acl_history.json": false,
	}
	for _, c := range store.gatherCalls {
		if c.cid != args.CollectiveID || c.partnerID != args.PartnerID {
			t.Fatalf("domain %s gathered with (%q,%q), want (%q,%q)", c.domain, c.cid, c.partnerID, args.CollectiveID, args.PartnerID)
		}
		wantDomains[c.domain] = true
	}
	for d, called := range wantDomains {
		if !called {
			t.Errorf("domain %s was never gathered", d)
		}
	}
	if store.completedID != "req-1" {
		t.Errorf("completedID = %q, want req-1", store.completedID)
	}
	if len(store.completedArch) == 0 {
		t.Error("expected a non-empty archive")
	}
}

func TestRunDataExport_DomainFailureMarksFailedNotStuck(t *testing.T) {
	store := &fakeStore{gatherErr: map[string]error{"acl_history.json": errors.New("db down")}}
	d := testDeps(store, &fakeEnqueuer{})
	args := Args{RequestID: "req-2", CollectiveID: "c-uuid", PartnerID: vCaller}
	if err := d.RunDataExport(context.Background(), args); err != nil {
		t.Fatalf("RunDataExport should swallow a terminal domain failure, got err: %v", err)
	}
	if store.failedID != "req-2" {
		t.Errorf("failedID = %q, want req-2", store.failedID)
	}
	if store.completedID != "" {
		t.Error("a failed gather must not be marked completed")
	}
}

func TestRunDataExport_FiresNotificationOnCompletion(t *testing.T) {
	store := &fakeStore{}
	d := testDeps(store, &fakeEnqueuer{})
	args := Args{RequestID: "req-3", CollectiveID: "c-uuid", PartnerID: vCaller}
	if err := d.RunDataExport(context.Background(), args); err != nil {
		t.Fatalf("RunDataExport error: %v", err)
	}
	if store.notifyCID != "c-uuid" || store.notifyPartner != vCaller {
		t.Fatalf("notify called with (%q,%q), want (c-uuid,%s)", store.notifyCID, store.notifyPartner, vCaller)
	}
}

// ---- buildExportZip (pure) ----------------------------------------------------

func TestBuildExportZip(t *testing.T) {
	files := map[string]json.RawMessage{
		"interactions.json": json.RawMessage(`{"a":1}`),
		"profile.json":      json.RawMessage(`{"b":2}`),
	}
	archive, err := buildExportZip(files)
	if err != nil {
		t.Fatalf("buildExportZip error: %v", err)
	}
	if len(archive) == 0 {
		t.Fatal("expected non-empty zip bytes")
	}
	// A real zip starts with the local file header signature.
	if len(archive) < 4 || archive[0] != 'P' || archive[1] != 'K' {
		t.Fatalf("archive does not look like a zip: % x", archive[:4])
	}
}
