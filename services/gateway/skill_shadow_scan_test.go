package main

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// --- fakes -------------------------------------------------------------------

type fakeShadowDispatchStore struct {
	staged          []stagedCandidateRow
	listErr         error
	claimed         map[string]bool // skillID -> whether MarkCandidateScanning should report claimed
	markScanningErr error
	markedScanning  []string // skillIDs actually marked
	pruneDeleted    int
	pruneErr        error
}

func (f *fakeShadowDispatchStore) ListStagedCandidates(_ context.Context, _ int) ([]stagedCandidateRow, error) {
	return f.staged, f.listErr
}

func (f *fakeShadowDispatchStore) MarkCandidateScanning(_ context.Context, skillID, _ string) (bool, error) {
	if f.markScanningErr != nil {
		return false, f.markScanningErr
	}
	f.markedScanning = append(f.markedScanning, skillID)
	if f.claimed == nil {
		return true, nil
	}
	return f.claimed[skillID], nil
}

func (f *fakeShadowDispatchStore) PruneSuperseded(_ context.Context, _ time.Duration) (int, error) {
	return f.pruneDeleted, f.pruneErr
}

func shadowDispatchServer(securityScans securityScanStore, jobs securityJobEnqueuer, dispatch shadowDispatchStore, scanner *skillspectorAdapter) *server {
	return &server{
		logger:          quietLogger(),
		securityScans:   securityScans,
		securityJobs:    jobs,
		shadowDispatch:  dispatch,
		securityScanner: scanner,
	}
}

// --- runShadowScanDispatch -----------------------------------------------------

func TestRunShadowScanDispatch_NoAdaptersConfigured(t *testing.T) {
	dispatch := &fakeShadowDispatchStore{staged: []stagedCandidateRow{{SkillID: "sk-1"}}}
	s := shadowDispatchServer(&fakeSecurityScanStore{}, &fakeSecurityJobEnqueuer{}, dispatch, nil)

	if err := s.runShadowScanDispatch(context.Background()); err != nil {
		t.Fatalf("runShadowScanDispatch: %v", err)
	}
	if len(dispatch.markedScanning) != 0 {
		t.Error("with no adapters configured, nothing should be claimed for scanning")
	}
}

func TestRunShadowScanDispatch_HappyPath(t *testing.T) {
	scanStore := &fakeSecurityScanStore{insertID: "scan-1"}
	jobs := &fakeSecurityJobEnqueuer{}
	dispatch := &fakeShadowDispatchStore{staged: []stagedCandidateRow{
		{SkillID: "sk-1", CollectiveID: "col-1", DriftCommit: "new-sha", ContentHash: "h"},
	}}
	s := shadowDispatchServer(scanStore, jobs, dispatch, newSkillspectorAdapter("http://fake", testSecuritySigner(t)))

	if err := s.runShadowScanDispatch(context.Background()); err != nil {
		t.Fatalf("runShadowScanDispatch: %v", err)
	}
	if len(dispatch.markedScanning) != 1 || dispatch.markedScanning[0] != "sk-1" {
		t.Errorf("expected sk-1 to be claimed for scanning, got %v", dispatch.markedScanning)
	}
	if len(jobs.calls) != 1 {
		t.Fatalf("want 1 enqueued adapter job, got %d", len(jobs.calls))
	}
	if !jobs.calls[0].IsShadow {
		t.Error("enqueued job must carry IsShadow=true")
	}
	if jobs.calls[0].ScanID != "scan-1" {
		t.Errorf("enqueued job scan id = %q, want scan-1", jobs.calls[0].ScanID)
	}
}

func TestRunShadowScanDispatch_ClaimRaceSkipsEnqueue(t *testing.T) {
	// The candidate decayed (drift moved again) between listing and claiming —
	// MarkCandidateScanning reports unclaimed. No adapter work should be
	// enqueued for a scan that will never be read (ADR-0181 §Slice 3 decay).
	scanStore := &fakeSecurityScanStore{insertID: "scan-1"}
	jobs := &fakeSecurityJobEnqueuer{}
	dispatch := &fakeShadowDispatchStore{
		staged:  []stagedCandidateRow{{SkillID: "sk-1", CollectiveID: "col-1"}},
		claimed: map[string]bool{"sk-1": false},
	}
	s := shadowDispatchServer(scanStore, jobs, dispatch, newSkillspectorAdapter("http://fake", testSecuritySigner(t)))

	if err := s.runShadowScanDispatch(context.Background()); err != nil {
		t.Fatalf("runShadowScanDispatch: %v", err)
	}
	if len(jobs.calls) != 0 {
		t.Errorf("a lost claim race must not enqueue adapter work: %v", jobs.calls)
	}
}

func TestRunShadowScanDispatch_PruneErrorDoesNotFailTick(t *testing.T) {
	dispatch := &fakeShadowDispatchStore{pruneErr: errors.New("db down")}
	s := shadowDispatchServer(&fakeSecurityScanStore{}, &fakeSecurityJobEnqueuer{}, dispatch, nil)

	if err := s.runShadowScanDispatch(context.Background()); err != nil {
		t.Fatalf("a prune failure should be logged, not fail the whole tick: %v", err)
	}
}

// --- runSecurityScan shadow branch ---------------------------------------------

type fakeShadowCandidateLoader struct {
	data   evalSkillData
	ok     bool
	onCall func()
}

func (f *fakeShadowCandidateLoader) loadStagedCandidate(_ context.Context, _ string) (evalSkillData, bool) {
	if f.onCall != nil {
		f.onCall()
	}
	return f.data, f.ok
}

func TestRunSecurityScan_ShadowLoadsCandidateNotLiveSkill(t *testing.T) {
	// A shadow scan must load the staged CANDIDATE, never the live skill —
	// the evalLoader fake below would prove the bundle came from the wrong
	// place if runSecurityScan fell through to it. A real adapter must be
	// registered so the code actually reaches the loader-selection branch
	// (an unregistered adapter short-circuits at "unknown adapter" first,
	// before either loader is ever consulted).
	scanStore := &fakeSecurityScanStore{}
	candidate := &fakeShadowCandidateLoader{ok: true, data: evalSkillData{
		ID: "sk-1", Name: "candidate-name", Body: "candidate body", Frontmatter: []byte(`{"name":"candidate-name"}`),
	}}
	liveLoaderCalled, shadowLoaderCalled := false, false
	candidate.onCall = func() { shadowLoaderCalled = true }
	liveLoader := fakeEvalSkillLoaderFunc(func(context.Context, string, string) (evalSkillData, bool) {
		liveLoaderCalled = true
		return evalSkillData{}, false
	})
	s := &server{
		logger:           quietLogger(),
		securityScans:    scanStore,
		shadowCandidates: candidate,
		evalLoader:       liveLoader,
		securityScanner:  newSkillspectorAdapter("http://127.0.0.1:1", testSecuritySigner(t)),
	}
	_ = s.runSecurityScan(context.Background(), SecurityScanArgs{
		ScanID: "scan-1", SkillID: "sk-1", CollectiveID: "col-1", Adapter: "skillspector", IsShadow: true,
	})
	if liveLoaderCalled {
		t.Error("a shadow scan must never consult the live-skill evalLoader")
	}
	if !shadowLoaderCalled {
		t.Error("want the shadow candidate loader actually consulted")
	}
}

func TestRunSecurityScan_NonShadowLoadsLiveSkill(t *testing.T) {
	// The symmetric case: a non-shadow scan must consult evalLoader, never
	// shadowCandidates.
	scanStore := &fakeSecurityScanStore{}
	shadowLoaderCalled := false
	candidate := &fakeShadowCandidateLoader{onCall: func() { shadowLoaderCalled = true }}
	liveLoaderCalled := false
	liveLoader := fakeEvalSkillLoaderFunc(func(context.Context, string, string) (evalSkillData, bool) {
		liveLoaderCalled = true
		return evalSkillData{ID: "sk-1", Name: "x", Frontmatter: []byte(`{}`)}, true
	})
	s := &server{
		logger:           quietLogger(),
		securityScans:    scanStore,
		shadowCandidates: candidate,
		evalLoader:       liveLoader,
		securityScanner:  newSkillspectorAdapter("http://127.0.0.1:1", testSecuritySigner(t)),
	}
	_ = s.runSecurityScan(context.Background(), SecurityScanArgs{
		ScanID: "scan-1", SkillID: "sk-1", CollectiveID: "col-1", Adapter: "skillspector", IsShadow: false,
	})
	if shadowLoaderCalled {
		t.Error("a non-shadow scan must never consult shadowCandidates")
	}
	if !liveLoaderCalled {
		t.Error("want the live evalLoader actually consulted")
	}
}

func TestRunSecurityScan_ShadowLoadFailureIsAnError(t *testing.T) {
	scanStore := &fakeSecurityScanStore{}
	candidate := &fakeShadowCandidateLoader{ok: false}
	s := &server{
		logger:           quietLogger(),
		securityScans:    scanStore,
		shadowCandidates: candidate,
		securityScanner:  newSkillspectorAdapter("http://127.0.0.1:1", testSecuritySigner(t)),
	}
	if err := s.runSecurityScan(context.Background(), SecurityScanArgs{
		ScanID: "scan-1", SkillID: "sk-1", CollectiveID: "col-1", Adapter: "skillspector", IsShadow: true,
	}); err != nil {
		t.Fatalf("runSecurityScan: %v", err)
	}
	result, ok := scanStore.completed["skillspector"]
	if !ok || result.Status != "error" {
		t.Errorf("want a persisted error result when the candidate fails to load, got %+v (ok=%v)", result, ok)
	}
}

// fakeEvalSkillLoaderFunc adapts a plain func to evalSkillLoader for one-off
// loader-selection assertions.
type fakeEvalSkillLoaderFunc func(context.Context, string, string) (evalSkillData, bool)

func (f fakeEvalSkillLoaderFunc) loadSkillForEval(ctx context.Context, skillID, collectiveID string) (evalSkillData, bool) {
	return f(ctx, skillID, collectiveID)
}

func (f fakeEvalSkillLoaderFunc) freezeSkillForEval(ctx context.Context, skillID, collectiveID, _ string) (evalSkillData, bool) {
	return f(ctx, skillID, collectiveID)
}

func (f fakeEvalSkillLoaderFunc) loadSkillVersion(ctx context.Context, skillID, collectiveID, _ string) (evalSkillData, bool) {
	return f(ctx, skillID, collectiveID)
}

// --- handleShadowScanDispatchNow (ADR-0181 §Slice 3, e2e chapter 70) ----------
// Same token-gate shape as handleGoldSweepNow (skill_gold_test.go) — lets e2e
// force a dispatch tick instead of waiting on the PeriodicJob's cadence.

func shadowDispatchNowReq(token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/internal/shadow-scan-dispatch", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestHandleShadowScanDispatchNow_TokenDisabled(t *testing.T) {
	s := &server{logger: quietLogger()}
	w := httptest.NewRecorder()
	s.handleShadowScanDispatchNow(w, shadowDispatchNowReq("anything"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (disabled)", w.Code)
	}
}

func TestHandleShadowScanDispatchNow_WrongToken(t *testing.T) {
	s := &server{logger: quietLogger(), shadowScanDispatchToken: "secret"}
	w := httptest.NewRecorder()
	s.handleShadowScanDispatchNow(w, shadowDispatchNowReq("wrong"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (wrong token)", w.Code)
	}
}

func TestHandleShadowScanDispatchNow_CorrectTokenRunsDispatch(t *testing.T) {
	dispatch := &fakeShadowDispatchStore{}
	s := &server{logger: quietLogger(), securityScans: &fakeSecurityScanStore{}, shadowDispatch: dispatch, shadowScanDispatchToken: "secret"}
	w := httptest.NewRecorder()
	s.handleShadowScanDispatchNow(w, shadowDispatchNowReq("secret"))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
}
