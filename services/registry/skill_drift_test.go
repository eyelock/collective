package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// --- resolveAdvertisedRef -----------------------------------------------------

func TestResolveAdvertisedRef(t *testing.T) {
	refs := map[string]string{
		"HEAD":                "aaa1",
		"refs/heads/main":     "aaa1",
		"refs/heads/feature":  "bbb2",
		"refs/tags/v1.0.0":    "tag-object-hash",
		"refs/tags/v1.0.0^{}": "ccc3",
		"refs/tags/light":     "ddd4",
	}
	tests := []struct {
		name   string
		ref    string
		want   string
		wantOK bool
	}{
		{"empty ref resolves HEAD", "", "aaa1", true},
		{"branch", "feature", "bbb2", true},
		{"annotated tag prefers peeled commit", "v1.0.0", "ccc3", true},
		{"lightweight tag uses its own hash", "light", "ddd4", true},
		{"missing ref", "gone", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := resolveAdvertisedRef(refs, tt.ref)
			if ok != tt.wantOK || got != tt.want {
				t.Errorf("resolveAdvertisedRef(%q) = %q, %v — want %q, %v", tt.ref, got, ok, tt.want, tt.wantOK)
			}
		})
	}
}

// --- sweepDrift ---------------------------------------------------------------

type fakeRefLister struct {
	calls []string // urls, in call order
	refs  map[string]map[string]string
	err   error
}

func (f *fakeRefLister) ListRefs(_ context.Context, url string) (map[string]string, error) {
	f.calls = append(f.calls, url)
	if f.err != nil {
		return nil, f.err
	}
	return f.refs[url], nil
}

type fakeDriftStore struct {
	due       []driftDueRow
	recorded  map[string]string // skillID -> observed hash
	touched   []string
	isNewFunc func(skillID, observed string) bool // nil = always false
}

func (f *fakeDriftStore) ListDriftDueImports(_ context.Context, _ time.Duration, _ int) ([]driftDueRow, error) {
	return f.due, nil
}
func (f *fakeDriftStore) RecordDriftCheck(_ context.Context, skillID, observed string) (bool, error) {
	if f.recorded == nil {
		f.recorded = map[string]string{}
	}
	f.recorded[skillID] = observed
	if f.isNewFunc != nil {
		return f.isNewFunc(skillID, observed), nil
	}
	return false, nil
}
func (f *fakeDriftStore) TouchDriftCheck(_ context.Context, skillID string) error {
	f.touched = append(f.touched, skillID)
	return nil
}

// fakeCandidateStager is the sweepDrift test double for the slice-3 staging
// seam — nil is passed in slice-2-only tests since sweepDrift tolerates it.
type fakeCandidateStager struct {
	staged []string // skillIDs staged, in call order
	err    error
}

func (f *fakeCandidateStager) StageCandidate(_ context.Context, row driftDueRow, _ string) error {
	f.staged = append(f.staged, row.SkillID)
	return f.err
}

func TestSweepDrift_DedupsSameSource(t *testing.T) {
	// Three imports, two sharing (url, ref) — the shared pair must cost the
	// host ONE ls-refs call, fanned out to both rows (ADR-0181 §Slice 2).
	store := &fakeDriftStore{due: []driftDueRow{
		{SkillID: "sk-1", SourceURL: "https://host/a.git", SourceRef: "main", ResolvedCommit: "old"},
		{SkillID: "sk-2", SourceURL: "https://host/a.git", SourceRef: "main", ResolvedCommit: "old"},
		{SkillID: "sk-3", SourceURL: "https://host/b.git", SourceRef: "", ResolvedCommit: "old"},
	}}
	lister := &fakeRefLister{refs: map[string]map[string]string{
		"https://host/a.git": {"refs/heads/main": "new-sha"},
		"https://host/b.git": {"HEAD": "old"},
	}}
	sweepDrift(context.Background(), store, lister, nil, slog.Default())

	if len(lister.calls) != 2 {
		t.Fatalf("want 2 ls-refs calls (deduped), got %d: %v", len(lister.calls), lister.calls)
	}
	if store.recorded["sk-1"] != "new-sha" || store.recorded["sk-2"] != "new-sha" {
		t.Errorf("shared-source rows should both record the observed hash: %v", store.recorded)
	}
	if store.recorded["sk-3"] != "old" {
		t.Errorf("unchanged upstream should still record (clears any stale drift): %v", store.recorded)
	}
}

func TestSweepDrift_NewDriftStagesCandidate(t *testing.T) {
	// A genuinely new drift observation must trigger staging; an unchanged-
	// upstream row (still resolved, or repeat confirmation of known drift)
	// must not — staging a fetch for every tick would defeat the whole point
	// of the isNewDrift signal (ADR-0181 §Slice 3).
	store := &fakeDriftStore{
		due: []driftDueRow{
			{SkillID: "sk-1", SourceURL: "https://host/a.git", SourceRef: "main", ResolvedCommit: "old"},
			{SkillID: "sk-2", SourceURL: "https://host/b.git", SourceRef: "main", ResolvedCommit: "same"},
		},
		isNewFunc: func(skillID, _ string) bool { return skillID == "sk-1" },
	}
	lister := &fakeRefLister{refs: map[string]map[string]string{
		"https://host/a.git": {"refs/heads/main": "new-sha"},
		"https://host/b.git": {"refs/heads/main": "same"},
	}}
	stager := &fakeCandidateStager{}
	sweepDrift(context.Background(), store, lister, stager, slog.Default())

	if len(stager.staged) != 1 || stager.staged[0] != "sk-1" {
		t.Errorf("only the newly-drifted row should be staged, got %v", stager.staged)
	}
}

func TestSweepDrift_FailedHostTouchesNotRecords(t *testing.T) {
	// An unreachable host bumps last_checked_at (so it retries on the normal
	// floor, not every tick) but must never write a drift observation.
	store := &fakeDriftStore{due: []driftDueRow{
		{SkillID: "sk-1", SourceURL: "https://down/a.git", SourceRef: "main", ResolvedCommit: "old"},
	}}
	lister := &fakeRefLister{err: errors.New("connect: host unreachable")}
	sweepDrift(context.Background(), store, lister, nil, slog.Default())

	if len(store.recorded) != 0 {
		t.Errorf("failed check must not record drift: %v", store.recorded)
	}
	if len(store.touched) != 1 || store.touched[0] != "sk-1" {
		t.Errorf("failed check must touch the row: %v", store.touched)
	}
}

func TestSweepDrift_VanishedRefTouchesNotRecords(t *testing.T) {
	// A recorded ref no longer advertised upstream (deleted branch) is treated
	// as a failed check in this slice — retried on cadence, never recorded as
	// a drift observation.
	store := &fakeDriftStore{due: []driftDueRow{
		{SkillID: "sk-1", SourceURL: "https://host/a.git", SourceRef: "gone-branch", ResolvedCommit: "old"},
	}}
	lister := &fakeRefLister{refs: map[string]map[string]string{
		"https://host/a.git": {"refs/heads/main": "aaa"},
	}}
	sweepDrift(context.Background(), store, lister, nil, slog.Default())

	if len(store.recorded) != 0 {
		t.Errorf("vanished ref must not record drift: %v", store.recorded)
	}
	if len(store.touched) != 1 {
		t.Errorf("vanished ref must touch the row: %v", store.touched)
	}
}

// --- handleCheckSkillUpdate ---------------------------------------------------

func checkUpdateRequest(t *testing.T, skillID string) *http.Request {
	t.Helper()
	r := pluginRequest(http.MethodPost, "/v1/workspaces/kai/skills/"+skillID+"/check-update", "")
	r.SetPathValue("slug", "kai")
	r.SetPathValue("id", skillID)
	return r
}

func TestHandleCheckSkillUpdate_PinnedIsLabeledNotChecked(t *testing.T) {
	pinned := strings.Repeat("a", 40)
	lister := &fakeRefLister{}
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{SkillID: "sk-1", SourceURL: "https://host/a.git", SourceRef: pinned, ResolvedCommit: pinned}, true, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: testSkillWsID, agentWsID: testSkillWsID}
		s.driftLister = lister
	})
	w := httptest.NewRecorder()
	s.handleCheckSkillUpdate(w, checkUpdateRequest(t, "sk-1"))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(lister.calls) != 0 {
		t.Error("a pinned import must not hit the network")
	}
	if !strings.Contains(w.Body.String(), "not monitored by design") {
		t.Errorf("pinned response must carry the opt-out label: %s", w.Body.String())
	}
}

func TestHandleCheckSkillUpdate_InsideFloorAnswersFromCache(t *testing.T) {
	recent := time.Now().Add(-time.Minute)
	lister := &fakeRefLister{}
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{
				SkillID: "sk-1", SourceURL: "https://host/a.git", SourceRef: "main",
				ResolvedCommit: "old", LastCheckedAt: &recent, DriftCommit: "new-sha",
			}, true, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: testSkillWsID, agentWsID: testSkillWsID}
		s.driftLister = lister
	})
	w := httptest.NewRecorder()
	s.handleCheckSkillUpdate(w, checkUpdateRequest(t, "sk-1"))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(lister.calls) != 0 {
		t.Error("inside the manual floor the endpoint must not re-fetch")
	}
	body := w.Body.String()
	if !strings.Contains(body, `"status":"cached"`) || !strings.Contains(body, `"update_available":true`) {
		t.Errorf("cached answer must carry last-known drift state: %s", body)
	}
}

func TestHandleCheckSkillUpdate_PastFloorChecksAndRecords(t *testing.T) {
	old := time.Now().Add(-24 * time.Hour)
	lister := &fakeRefLister{refs: map[string]map[string]string{
		"https://host/a.git": {"refs/heads/main": "new-sha"},
	}}
	var recordedSkill, recordedHash string
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{
				SkillID: "sk-1", SourceURL: "https://host/a.git", SourceRef: "main",
				ResolvedCommit: "old", LastCheckedAt: &old,
			}, true, nil
		},
		recordDriftCheckFn: func(_ context.Context, skillID, observed string) (bool, error) {
			recordedSkill, recordedHash = skillID, observed
			return false, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: testSkillWsID, agentWsID: testSkillWsID}
		s.driftLister = lister
	})
	w := httptest.NewRecorder()
	s.handleCheckSkillUpdate(w, checkUpdateRequest(t, "sk-1"))

	if w.Code != http.StatusOK {
		t.Fatalf("want 200, got %d: %s", w.Code, w.Body.String())
	}
	if len(lister.calls) != 1 {
		t.Fatalf("past the floor the endpoint must check upstream once, got %d calls", len(lister.calls))
	}
	if recordedSkill != "sk-1" || recordedHash != "new-sha" {
		t.Errorf("check must record the observation: got (%q, %q)", recordedSkill, recordedHash)
	}
}

func TestHandleCheckSkillUpdate_NotAnImport(t *testing.T) {
	ps := &fakePluginStore{
		getSkillWsForSkillFn: skillInValidWs,
		getExternalImportFn: func(_ context.Context, _ string) (externalImportRow, bool, error) {
			return externalImportRow{}, false, nil
		},
	}
	s := pluginServerWith(ps, func(s *server) {
		s.workspaces = &fakeWorkspaceStore{resolveWsID: testSkillWsID, agentWsID: testSkillWsID}
	})
	w := httptest.NewRecorder()
	s.handleCheckSkillUpdate(w, checkUpdateRequest(t, "sk-1"))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("want 400 for a non-imported skill, got %d: %s", w.Code, w.Body.String())
	}
}
