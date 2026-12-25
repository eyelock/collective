package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/libs/skillspec"
)

// testSecuritySigner is a throwaway signer for minting/verifying call-tokens
// in these adapter tests — the sidecar Scan() call mints one unconditionally.
func testSecuritySigner(t *testing.T) *auth.Signer {
	t.Helper()
	signer, err := auth.GenerateSigner("http://gateway.local")
	if err != nil {
		t.Fatalf("GenerateSigner: %v", err)
	}
	return signer
}

// ---- fakes ------------------------------------------------------------------

type fakeSecurityScanStore struct {
	scanSkillID string // skill the stored scan belongs to; empty matches any
	insertID    string
	insertErr   error
	adapters    []string

	completed        map[string]AdapterResult // adapter -> result
	pending          int
	pendingCallCount int

	finalizeCalled bool
	finalizeErr    error

	listErr error
	list    []securityScanListItem
	getErr  error
	getOK   bool
	get     securityScanDetail

	insertHash string
}

func (f *fakeSecurityScanStore) InsertScan(_ context.Context, _, _, _, hash string, adapters []string) (string, error) {
	f.adapters = adapters
	f.insertHash = hash
	return f.insertID, f.insertErr
}
func (f *fakeSecurityScanStore) InsertShadowScan(_ context.Context, _, _, _, _ string, adapters []string) (string, error) {
	f.adapters = adapters
	return f.insertID, f.insertErr
}
func (f *fakeSecurityScanStore) UpdateResultRunning(_ context.Context, _, _ string) error { return nil }
func (f *fakeSecurityScanStore) CompleteResult(_ context.Context, _, adapter string, result AdapterResult) error {
	if f.completed == nil {
		f.completed = map[string]AdapterResult{}
	}
	f.completed[adapter] = result
	return nil
}
func (f *fakeSecurityScanStore) PendingResultCount(_ context.Context, _ string) (int, error) {
	f.pendingCallCount++
	return f.pending, nil
}
func (f *fakeSecurityScanStore) FinalizeScan(_ context.Context, _ string) error {
	f.finalizeCalled = true
	return f.finalizeErr
}
func (f *fakeSecurityScanStore) ListScans(_ context.Context, _, _ string) ([]securityScanListItem, error) {
	return f.list, f.listErr
}
func (f *fakeSecurityScanStore) GetScan(_ context.Context, skillID, _, _ string) (securityScanDetail, bool, error) {
	if f.scanSkillID != "" && skillID != f.scanSkillID {
		return securityScanDetail{}, false, nil
	}
	return f.get, f.getOK, f.getErr
}

type fakeSecurityJobEnqueuer struct {
	calls []SecurityScanArgs
	err   error
}

func (f *fakeSecurityJobEnqueuer) enqueueSecurityScan(_ context.Context, args SecurityScanArgs) error {
	f.calls = append(f.calls, args)
	return f.err
}

func securityServer(store securityScanStore, jobs securityJobEnqueuer, scanner *skillspectorAdapter, loader evalSkillLoader) *server {
	return allowSkill(&server{
		logger:          quietLogger(),
		collectives:     happyResolver(),
		securityScans:   store,
		securityJobs:    jobs,
		securityScanner: scanner,
		evalLoader:      loader,
	})
}

// ---- aggregateScan (pure) -----------------------------------------------------

func TestAggregateScan(t *testing.T) {
	cases := []struct {
		name       string
		results    []securityScanResultRow
		wantStatus string
		wantSev    string
	}{
		{"no results is inconclusive", nil, "inconclusive", ""},
		{
			"all passed, no severity -> clean",
			[]securityScanResultRow{{Adapter: "skillspector", Status: "passed", Severity: ""}},
			"clean", "",
		},
		{
			"one flagged -> flagged, worst severity wins",
			[]securityScanResultRow{
				{Adapter: "a", Status: "passed", Severity: "low"},
				{Adapter: "b", Status: "flagged", Severity: "high"},
			},
			"flagged", "high",
		},
		{
			"any error -> inconclusive even if others clean (fail-closed)",
			[]securityScanResultRow{
				{Adapter: "a", Status: "passed", Severity: ""},
				{Adapter: "b", Status: "error", Severity: ""},
			},
			"inconclusive", "",
		},
		{
			"error outranks flagged in status but severity still tracked",
			[]securityScanResultRow{
				{Adapter: "a", Status: "flagged", Severity: "critical"},
				{Adapter: "b", Status: "error", Severity: ""},
			},
			"inconclusive", "critical",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			status, sev := aggregateScan(c.results)
			if status != c.wantStatus {
				t.Errorf("status = %q, want %q", status, c.wantStatus)
			}
			if sev != c.wantSev {
				t.Errorf("severity = %q, want %q", sev, c.wantSev)
			}
		})
	}
}

// ---- buildSkillBundle ---------------------------------------------------------

func TestBuildSkillBundle(t *testing.T) {
	sk := evalSkillData{
		ID:          "sk-1",
		Name:        "my-skill",
		Body:        "Do the thing.",
		Frontmatter: json.RawMessage(`{"description":"a test skill"}`),
	}
	bundle, err := buildSkillBundle(sk)
	if err != nil {
		t.Fatalf("buildSkillBundle: %v", err)
	}
	if bundle.SkillID != "sk-1" {
		t.Errorf("SkillID = %q, want sk-1", bundle.SkillID)
	}
	content, ok := bundle.Files["SKILL.md"]
	if !ok {
		t.Fatal("expected a SKILL.md file in the bundle")
	}
	if !containsAll(content, "---", "name: my-skill", "description: a test skill", "Do the thing.") {
		t.Errorf("SKILL.md missing expected content:\n%s", content)
	}
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !stringsContains(s, sub) {
			return false
		}
	}
	return true
}

func stringsContains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// ---- skillspectorAdapter.Scan --------------------------------------------------

func TestSkillspectorAdapterScan_Passed(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/scan" {
			t.Errorf("unexpected path %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"risk_assessment":{"score":5,"severity":"LOW","recommendation":"SAFE"},"issues":[]}`))
	}))
	defer ts.Close()

	a := newSkillspectorAdapter(ts.URL, testSecuritySigner(t))
	result := a.Scan(context.Background(), SkillBundle{SkillID: "00000000-0000-0000-0000-000000000099", Files: map[string]string{"SKILL.md": "hi"}}, "c-1")
	if result.Status != "passed" {
		t.Errorf("Status = %q, want passed", result.Status)
	}
	if result.RiskScore != 5 || result.Severity != "low" {
		t.Errorf("got risk=%d severity=%q", result.RiskScore, result.Severity)
	}
}

func TestSkillspectorAdapterScan_Flagged(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"risk_assessment":{"score":80,"severity":"HIGH","recommendation":"DO_NOT_INSTALL"},
			"issues":[{"id":"AST05","category":"prompt-injection","severity":"HIGH","confidence":"high","location":"SKILL.md:3"}]}`))
	}))
	defer ts.Close()

	a := newSkillspectorAdapter(ts.URL, testSecuritySigner(t))
	result := a.Scan(context.Background(), SkillBundle{SkillID: "00000000-0000-0000-0000-000000000099", Files: map[string]string{"SKILL.md": "hi"}}, "c-1")
	if result.Status != "flagged" {
		t.Errorf("Status = %q, want flagged", result.Status)
	}
	if len(result.Findings) != 1 {
		t.Fatalf("expected 1 finding, got %d", len(result.Findings))
	}
	if result.Findings[0].Severity != skillspec.SeverityError {
		t.Errorf("HIGH severity issue should map to skillspec.SeverityError, got %q", result.Findings[0].Severity)
	}
}

func TestSkillspectorAdapterScan_SidecarUnreachable(t *testing.T) {
	a := newSkillspectorAdapter("http://127.0.0.1:1", testSecuritySigner(t)) // nothing listens here
	result := a.Scan(context.Background(), SkillBundle{SkillID: "00000000-0000-0000-0000-000000000099", Files: map[string]string{"SKILL.md": "hi"}}, "c-1")
	if result.Status != "error" {
		t.Errorf("Status = %q, want error", result.Status)
	}
	if result.ErrMessage == "" {
		t.Error("expected an ErrMessage")
	}
}

func TestSkillspectorAdapterScan_SidecarErrorResponse(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"skillspector CLI not found in image"}`))
	}))
	defer ts.Close()

	a := newSkillspectorAdapter(ts.URL, testSecuritySigner(t))
	result := a.Scan(context.Background(), SkillBundle{SkillID: "00000000-0000-0000-0000-000000000099", Files: map[string]string{"SKILL.md": "hi"}}, "c-1")
	if result.Status != "error" {
		t.Errorf("Status = %q, want error", result.Status)
	}
}

func TestNewSkillspectorAdapter_EmptyURL(t *testing.T) {
	if a := newSkillspectorAdapter("", testSecuritySigner(t)); a != nil {
		t.Errorf("expected nil adapter for empty base URL, got %+v", a)
	}
}

// ---- handleSecurityScanRun ------------------------------------------------------

func TestHandleSecurityScanRun_NoScannerConfigured(t *testing.T) {
	s := securityServer(&fakeSecurityScanStore{}, &fakeSecurityJobEnqueuer{}, nil, fakeEvalLoader{ok: true})
	req := ctxReq(http.MethodPost, "/v1/skills/00000000-0000-0000-0000-000000000099/security/runs", "", vCaller, vSlug, map[string]string{"id": "00000000-0000-0000-0000-000000000099"})
	w := httptest.NewRecorder()
	s.handleSecurityScanRun(w, req)
	if w.Code != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want %d", w.Code, http.StatusServiceUnavailable)
	}
}

func TestHandleSecurityScanRun_SkillNotFound(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"risk_assessment":{"score":0,"severity":"","recommendation":"SAFE"},"issues":[]}`))
	}))
	defer ts.Close()
	s := securityServer(&fakeSecurityScanStore{}, &fakeSecurityJobEnqueuer{}, newSkillspectorAdapter(ts.URL, testSecuritySigner(t)), fakeEvalLoader{ok: false})
	req := ctxReq(http.MethodPost, "/v1/skills/00000000-0000-0000-0000-000000000099/security/runs", "", vCaller, vSlug, map[string]string{"id": "00000000-0000-0000-0000-000000000099"})
	w := httptest.NewRecorder()
	s.handleSecurityScanRun(w, req)
	if w.Code != http.StatusNotFound {
		t.Errorf("status = %d, want %d", w.Code, http.StatusNotFound)
	}
}

func TestHandleSecurityScanRun_EnqueuesOnePerAdapter(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"risk_assessment":{"score":0,"severity":"","recommendation":"SAFE"},"issues":[]}`))
	}))
	defer ts.Close()
	store := &fakeSecurityScanStore{insertID: "scan-1"}
	jobs := &fakeSecurityJobEnqueuer{}
	s := securityServer(store, jobs, newSkillspectorAdapter(ts.URL, testSecuritySigner(t)), fakeEvalLoader{ok: true, data: evalSkillData{ID: "00000000-0000-0000-0000-000000000099", Name: "n", Body: "b", Frontmatter: json.RawMessage(`{}`)}})
	req := ctxReq(http.MethodPost, "/v1/skills/00000000-0000-0000-0000-000000000099/security/runs", "", vCaller, vSlug, map[string]string{"id": "00000000-0000-0000-0000-000000000099"})
	w := httptest.NewRecorder()
	s.handleSecurityScanRun(w, req)
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want %d, body=%s", w.Code, http.StatusAccepted, w.Body.String())
	}
	if len(jobs.calls) != 1 || jobs.calls[0].Adapter != "skillspector" {
		t.Errorf("expected exactly one enqueue for adapter 'skillspector', got %+v", jobs.calls)
	}
	if len(store.adapters) != 1 || store.adapters[0] != "skillspector" {
		t.Errorf("expected InsertScan called with ['skillspector'], got %v", store.adapters)
	}
	// The scan examines the version frozen at request time (ADR-0186 §2).
	if store.insertHash != "h-frozen" || len(jobs.calls) != 1 || jobs.calls[0].VersionID != "v-frozen" {
		t.Errorf("scan hash %q, job version %+v; want the frozen version", store.insertHash, jobs.calls)
	}
}

// ---- runSecurityScan / finishResult join logic -----------------------------

func TestRunSecurityScan_FinalizesOnLastResult(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"risk_assessment":{"score":0,"severity":"","recommendation":"SAFE"},"issues":[]}`))
	}))
	defer ts.Close()
	store := &fakeSecurityScanStore{pending: 0} // no other adapters still pending
	s := securityServer(store, &fakeSecurityJobEnqueuer{}, newSkillspectorAdapter(ts.URL, testSecuritySigner(t)),
		fakeEvalLoader{ok: true, data: evalSkillData{ID: "00000000-0000-0000-0000-000000000099", Name: "n", Body: "b", Frontmatter: json.RawMessage(`{}`)}})

	err := s.runSecurityScan(context.Background(), SecurityScanArgs{ScanID: "scan-1", SkillID: "00000000-0000-0000-0000-000000000099", Adapter: "skillspector"})
	if err != nil {
		t.Fatalf("runSecurityScan: %v", err)
	}
	if !store.finalizeCalled {
		t.Error("expected FinalizeScan to be called when no results are pending")
	}
	if got := store.completed["skillspector"].Status; got != "passed" {
		t.Errorf("completed status = %q, want passed", got)
	}
}

func TestRunSecurityScan_DoesNotFinalizeWhilePending(t *testing.T) {
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"risk_assessment":{"score":0,"severity":"","recommendation":"SAFE"},"issues":[]}`))
	}))
	defer ts.Close()
	store := &fakeSecurityScanStore{pending: 1} // another adapter still running
	s := securityServer(store, &fakeSecurityJobEnqueuer{}, newSkillspectorAdapter(ts.URL, testSecuritySigner(t)),
		fakeEvalLoader{ok: true, data: evalSkillData{ID: "00000000-0000-0000-0000-000000000099", Name: "n", Body: "b", Frontmatter: json.RawMessage(`{}`)}})

	if err := s.runSecurityScan(context.Background(), SecurityScanArgs{ScanID: "scan-1", SkillID: "00000000-0000-0000-0000-000000000099", Adapter: "skillspector"}); err != nil {
		t.Fatalf("runSecurityScan: %v", err)
	}
	if store.finalizeCalled {
		t.Error("did not expect FinalizeScan while another adapter is still pending")
	}
}

func TestRunSecurityScan_UnknownAdapter(t *testing.T) {
	store := &fakeSecurityScanStore{pending: 0}
	s := securityServer(store, &fakeSecurityJobEnqueuer{}, nil,
		fakeEvalLoader{ok: true, data: evalSkillData{ID: "00000000-0000-0000-0000-000000000099", Name: "n", Body: "b", Frontmatter: json.RawMessage(`{}`)}})

	if err := s.runSecurityScan(context.Background(), SecurityScanArgs{ScanID: "scan-1", SkillID: "00000000-0000-0000-0000-000000000099", Adapter: "does-not-exist"}); err != nil {
		t.Fatalf("runSecurityScan: %v", err)
	}
	if got := store.completed["does-not-exist"].Status; got != "error" {
		t.Errorf("unknown adapter should complete as error, got %q", got)
	}
}
