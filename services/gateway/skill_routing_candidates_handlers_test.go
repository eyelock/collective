package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/eyelock/collective/services/gateway/internal/perms"
	"github.com/eyelock/collective/services/gateway/internal/platformmodeladmin"
)

// ---- fakeRoutingCandidateStore ----------------------------------------------

type fakeRoutingCandidateStore struct {
	universe []routingSkillRef

	windowCalls int64
	windowCost  float64
	windowErr   error

	curVendor, curModel string
	curRate             float64
	curFound            bool
	curErr              error

	evalCalls int64
	evalAvg   float64
	evalErr   error

	ownerScope string
	scopeErr   error

	candidate      routingCandidateRow
	candidateFound bool
	getErr         error

	upserted  routingCandidateRow
	upsertID  string
	upsertErr error

	statusSet      string
	dismissedUntil *time.Time
	setStatusErr   error

	sweepStarted   bool
	sweepRunsTotal int
	startSweepErr  error

	sweepDone, sweepTotal int
	recordErr             error

	provenEvalID, provenVendor, provenModel string
	markProvenErr                           error

	spentCents int
	spentErr   error

	bearer  string
	capCent int
	settOK  bool
	settErr error

	acceptSweepBy string
	acceptErr     error

	acceptDialSkillID, acceptDialCandidateID, acceptDialBy, acceptDialEval, acceptDialVendor, acceptDialModel string
	acceptDialErr                                                                                             error

	revertedSkill string
	revertErr     error

	workspaceID, fidelity, acceptedVendor, acceptedModel, acceptedEvalID string
	stateFound                                                           bool
	stateErr                                                             error

	ownerPartnerID string
	ownerFound     bool
	ownerErr       error

	notified []string
	notifErr error
}

func (f *fakeRoutingCandidateStore) CandidateUniverse(context.Context) ([]routingSkillRef, error) {
	return f.universe, nil
}
func (f *fakeRoutingCandidateStore) WindowStats(context.Context, string, string, time.Time) (int64, float64, error) {
	return f.windowCalls, f.windowCost, f.windowErr
}
func (f *fakeRoutingCandidateStore) CurrentServingModel(context.Context, string, string, time.Time) (string, string, float64, bool, error) {
	return f.curVendor, f.curModel, f.curRate, f.curFound, f.curErr
}
func (f *fakeRoutingCandidateStore) EvalCostHistory(context.Context, string, string) (int64, float64, error) {
	return f.evalCalls, f.evalAvg, f.evalErr
}
func (f *fakeRoutingCandidateStore) GetCandidate(context.Context, string, string) (routingCandidateRow, bool, error) {
	return f.candidate, f.candidateFound, f.getErr
}
func (f *fakeRoutingCandidateStore) UpsertCandidate(_ context.Context, row routingCandidateRow) (string, error) {
	f.upserted = row
	if f.upsertID == "" {
		f.upsertID = "cand-1"
	}
	return f.upsertID, f.upsertErr
}
func (f *fakeRoutingCandidateStore) SetStatus(_ context.Context, _ string, status string, until *time.Time) error {
	f.statusSet = status
	f.dismissedUntil = until
	return f.setStatusErr
}
func (f *fakeRoutingCandidateStore) StartSweep(_ context.Context, _ string, runsTotal int) error {
	f.sweepStarted = true
	f.sweepRunsTotal = runsTotal
	return f.startSweepErr
}
func (f *fakeRoutingCandidateStore) RecordSweepRunDone(context.Context, string) (int, int, error) {
	f.sweepDone++
	return f.sweepDone, f.sweepTotal, f.recordErr
}
func (f *fakeRoutingCandidateStore) MarkProven(_ context.Context, _, evalID, vendor, model string) error {
	f.provenEvalID, f.provenVendor, f.provenModel = evalID, vendor, model
	return f.markProvenErr
}
func (f *fakeRoutingCandidateStore) SweepSpentCents(context.Context, string, time.Time) (int, error) {
	return f.spentCents, f.spentErr
}
func (f *fakeRoutingCandidateStore) RoutingSweepSettings(context.Context, string) (string, int, bool, error) {
	return f.bearer, f.capCent, f.settOK, f.settErr
}
func (f *fakeRoutingCandidateStore) AcceptSweep(_ context.Context, _, acceptedBy string) error {
	f.acceptSweepBy = acceptedBy
	return f.acceptErr
}
func (f *fakeRoutingCandidateStore) AcceptDial(_ context.Context, skillID, candidateID, acceptedBy, evalID, vendor, model string) error {
	f.acceptDialSkillID, f.acceptDialCandidateID, f.acceptDialBy = skillID, candidateID, acceptedBy
	f.acceptDialEval, f.acceptDialVendor, f.acceptDialModel = evalID, vendor, model
	return f.acceptDialErr
}
func (f *fakeRoutingCandidateStore) RevertDial(_ context.Context, skillID string) error {
	f.revertedSkill = skillID
	return f.revertErr
}
func (f *fakeRoutingCandidateStore) WorkspaceOwnerScope(context.Context, string, string) (string, error) {
	return f.ownerScope, f.scopeErr
}

func (f *fakeRoutingCandidateStore) SkillRoutingState(context.Context, string, string) (string, string, string, string, string, bool, error) {
	return f.workspaceID, f.fidelity, f.acceptedVendor, f.acceptedModel, f.acceptedEvalID, f.stateFound, f.stateErr
}
func (f *fakeRoutingCandidateStore) WorkspaceOwnerPartner(context.Context, string) (string, bool, error) {
	return f.ownerPartnerID, f.ownerFound, f.ownerErr
}
func (f *fakeRoutingCandidateStore) NotifyPartner(_ context.Context, _, _, notificationType, _ string) error {
	f.notified = append(f.notified, notificationType)
	return f.notifErr
}

func routingServer(rc routingCandidateStore, permChecker perms.Checker, admins platformmodeladmin.Store, silver silverStore, jobs evalJobEnqueuer) *server {
	return &server{
		logger:            quietLogger(),
		collectives:       happyResolver(),
		routingCandidates: rc,
		perms:             permChecker,
		platformAdmins:    admins,
		silver:            silver,
		evalJobs:          jobs,
	}
}

func routingReq(method, path, body, skillID string) *http.Request {
	return ctxReq(method, path, body, vCaller, vSlug, map[string]string{"id": skillID})
}

// ---- handleAcceptSweep: §5 bearer-policy authz notches ----------------------

func TestHandleAcceptSweep_PlatformBearerRequiresPlatformAdmin(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		bearer: "platform", capCent: 500, settOK: true,
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested", CandidateModels: []routingCandidateModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, SweepCostEst: 0.1},
	}
	admins := fakePlatformModelAdminStore{allow: false}
	s := routingServer(rc, &fakePerms{allow: true}, admins, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptSweep(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-sweep", "", vUUID))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (platform bearer, caller is not a platform model admin), body=%s", w.Code, w.Body.String())
	}
}

func TestHandleAcceptSweep_PlatformBearerAllowsPlatformAdmin(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		bearer: "platform", capCent: 500, settOK: true,
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested", CandidateModels: []routingCandidateModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, SweepCostEst: 0.1},
	}
	admins := fakePlatformModelAdminStore{allow: true}
	silver := &fakeSilverStore{insertID: "run-1"}
	jobs := &fakeEvalJobs{}
	s := routingServer(rc, &fakePerms{allow: false}, admins, silver, jobs)
	w := httptest.NewRecorder()
	s.handleAcceptSweep(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-sweep", "", vUUID))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202, body=%s", w.Code, w.Body.String())
	}
	if !rc.sweepStarted {
		t.Fatalf("expected StartSweep to be called")
	}
	if len(jobs.enqueued) != 1 || jobs.enqueued[0].RunKind != "routing" {
		t.Fatalf("expected one routing-kind Silver run enqueued, got %+v", jobs.enqueued)
	}
}

func TestHandleAcceptSweep_CollectiveBearerRequiresSkillWriteOrAdmin(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		bearer: "collective", capCent: 500, settOK: true,
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested", CandidateModels: []routingCandidateModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, SweepCostEst: 0.1},
	}
	perms := &fakePerms{allow: false}
	s := routingServer(rc, perms, fakePlatformModelAdminStore{allow: false}, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptSweep(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-sweep", "", vUUID))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (neither skill:write nor collective:admin), body=%s", w.Code, w.Body.String())
	}
}

func TestHandleAcceptSweep_CollectiveBearerAllowsSkillWrite(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		bearer: "collective", capCent: 500, settOK: true,
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested", CandidateModels: []routingCandidateModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, SweepCostEst: 0.1},
	}
	perms := &fakePerms{allow: true} // first check (skill:write) passes
	s := routingServer(rc, perms, fakePlatformModelAdminStore{allow: false}, &fakeSilverStore{insertID: "r1"}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptSweep(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-sweep", "", vUUID))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202, body=%s", w.Code, w.Body.String())
	}
	if rc.acceptSweepBy != vCaller {
		t.Fatalf("expected AcceptSweep recorded for caller %q, got %q", vCaller, rc.acceptSweepBy)
	}
}

func TestHandleAcceptSweep_OverCapRefused(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		bearer: "platform", capCent: 5, settOK: true, // $0.05 cap
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested", CandidateModels: []routingCandidateModel{{Vendor: "anthropic", Model: "claude-haiku-4-5"}}, SweepCostEst: 5.0},
	}
	admins := fakePlatformModelAdminStore{allow: true}
	s := routingServer(rc, &fakePerms{allow: true}, admins, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptSweep(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-sweep", "", vUUID))
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (sweep estimate exceeds cap), body=%s", w.Code, w.Body.String())
	}
	if rc.sweepStarted {
		t.Fatalf("must never start a sweep that exceeds the cap")
	}
}

func TestHandleAcceptSweep_WrongStatusRefused(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		bearer: "platform", capCent: 500, settOK: true,
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "proven"},
	}
	s := routingServer(rc, &fakePerms{allow: true}, fakePlatformModelAdminStore{allow: true}, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptSweep(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-sweep", "", vUUID))
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (not in status=suggested), body=%s", w.Code, w.Body.String())
	}
}

// ---- handleAcceptDial (§4) ---------------------------------------------------

func TestHandleAcceptDial_RequiresProvenStatus(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested"},
	}
	s := routingServer(rc, &fakePerms{allow: true}, fakePlatformModelAdminStore{}, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptDial(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-dial", "", vUUID))
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409 (not proven), body=%s", w.Code, w.Body.String())
	}
}

func TestHandleAcceptDial_DeniedWithoutSkillWriteOrAdmin(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "proven", ProvenEvalID: "eval-1", ProvenVendor: "anthropic", ProvenModel: "claude-haiku-4-5"},
	}
	s := routingServer(rc, &fakePerms{allow: false}, fakePlatformModelAdminStore{}, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptDial(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-dial", "", vUUID))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404, body=%s", w.Code, w.Body.String())
	}
	if rc.acceptDialBy != "" {
		t.Fatalf("must never write the dial flip without authz")
	}
}

func TestHandleAcceptDial_Success(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "proven", ProvenEvalID: "eval-1", ProvenVendor: "anthropic", ProvenModel: "claude-haiku-4-5"},
	}
	s := routingServer(rc, &fakePerms{allow: true}, fakePlatformModelAdminStore{}, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleAcceptDial(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/accept-dial", "", vUUID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if rc.acceptDialBy != vCaller || rc.acceptDialEval != "eval-1" || rc.acceptDialVendor != "anthropic" || rc.acceptDialModel != "claude-haiku-4-5" {
		t.Fatalf("AcceptDial not called with expected evidence, got by=%q eval=%q vendor=%q model=%q",
			rc.acceptDialBy, rc.acceptDialEval, rc.acceptDialVendor, rc.acceptDialModel)
	}
}

// ---- handleDismissRoutingCandidate ------------------------------------------

func TestHandleDismissRoutingCandidate_SetsCoolOff(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, workspaceID: "ws1",
		candidateFound: true,
		candidate:      routingCandidateRow{ID: "cand-1", Status: "suggested"},
	}
	s := routingServer(rc, &fakePerms{allow: true}, fakePlatformModelAdminStore{}, &fakeSilverStore{}, &fakeEvalJobs{})
	w := httptest.NewRecorder()
	s.handleDismissRoutingCandidate(w, routingReq(http.MethodPost, "/v1/skills/s1/routing-candidate/dismiss", "", vUUID))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if rc.statusSet != "dismissed" || rc.dismissedUntil == nil || !rc.dismissedUntil.After(time.Now()) {
		t.Fatalf("expected status=dismissed with a future cool-off, got status=%q until=%v", rc.statusSet, rc.dismissedUntil)
	}
}

// ---- checkDialStaleness (§4 staleness reversion) ----------------------------

func TestCheckDialStaleness_RevertsWhenEvidenceNoLongerWins(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, fidelity: routingFidelityPreClassify, acceptedEvalID: "old-eval",
	}
	routing := fakeSkillRoutingStore{
		hashes:   map[string]string{"s1": "new-hash"}, // skill was edited — old row is now stale
		minCases: 0,
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "old-eval", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "old-hash", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	s := &server{logger: quietLogger(), routingCandidates: rc, skillRouting: routing}
	s.checkDialStaleness(context.Background(), "s1", "c1", routingCandidateRow{ID: "cand-1", Status: "accepted"})
	if rc.revertedSkill != "s1" {
		t.Fatalf("expected RevertDial called for the skill, got %q", rc.revertedSkill)
	}
	if rc.statusSet != "stale" {
		t.Fatalf("expected candidate status set to 'stale', got %q", rc.statusSet)
	}
}

func TestCheckDialStaleness_NoOpWhenEvidenceStillWins(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, fidelity: routingFidelityPreClassify, acceptedEvalID: "e1",
	}
	routing := fakeSkillRoutingStore{
		hashes:   map[string]string{"s1": "h1"},
		minCases: 0,
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	s := &server{logger: quietLogger(), routingCandidates: rc, skillRouting: routing}
	s.checkDialStaleness(context.Background(), "s1", "c1", routingCandidateRow{ID: "cand-1", Status: "accepted"})
	if rc.revertedSkill != "" {
		t.Fatalf("must not revert when the exact accepted evidence still wins")
	}
	if rc.statusSet != "" {
		t.Fatalf("must not transition the candidate status when evidence still holds")
	}
}

// TestCheckDialStaleness_NoOpWhenAcceptedStillQualifiesButNotCheapest pins the
// semantic choice: since deriveRoutingTargets returns EVERY qualifying
// candidate (not just the cheapest), "stale" must mean "dropped out of the
// qualifying set entirely" — not "no longer the cheapest option". A newer,
// cheaper passer showing up alongside the still-qualifying accepted model is
// a reason to suggest a switch (finishRoutingSweepRun's job), never a reason
// to revert an already-accepted, still-valid dial.
func TestCheckDialStaleness_NoOpWhenAcceptedStillQualifiesButNotCheapest(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		stateFound: true, fidelity: routingFidelityPreClassify, acceptedEvalID: "e1",
	}
	routing := fakeSkillRoutingStore{
		hashes:   map[string]string{"s1": "h1"},
		minCases: 0,
		candidates: []skillEvalCandidateRow{
			// Cheaper candidate now also qualifies — would sort first — but the
			// originally-accepted eval still qualifies too, so it's not stale.
			{SkillID: "s1", EvalID: "cheaper-eval", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 0, OutputPerMTok: 1},
			{SkillID: "s1", EvalID: "e1", Status: "passed", Vendor: "anthropic", Model: "claude-sonnet-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	s := &server{logger: quietLogger(), routingCandidates: rc, skillRouting: routing}
	s.checkDialStaleness(context.Background(), "s1", "c1", routingCandidateRow{ID: "cand-1", Status: "accepted"})
	if rc.revertedSkill != "" {
		t.Fatalf("must not revert when the accepted evidence still qualifies, even if no longer cheapest")
	}
	if rc.statusSet != "" {
		t.Fatalf("must not transition the candidate status when accepted evidence still qualifies")
	}
}

// ---- finishRoutingSweepRun (sweep completion hook) --------------------------

func TestFinishRoutingSweepRun_MarksProvenWhenDerivationClears(t *testing.T) {
	rc := &fakeRoutingCandidateStore{sweepTotal: 1, stateFound: true}
	routing := fakeSkillRoutingStore{
		hashes:   map[string]string{"s1": "h1"},
		minCases: 0,
		candidates: []skillEvalCandidateRow{
			{SkillID: "s1", EvalID: "new-eval", Status: "passed", Vendor: "anthropic", Model: "claude-haiku-4-5", ContentHash: "h1", CaseCount: 5, ModelEnabled: true, InputPerMTok: 1, OutputPerMTok: 5},
		},
	}
	s := &server{logger: quietLogger(), routingCandidates: rc, skillRouting: routing}
	s.finishRoutingSweepRun(context.Background(), SilverEvalArgs{
		SkillID: "s1", CollectiveID: "c1", RunKind: "routing", RoutingCandidateID: "cand-1",
	})
	if rc.provenEvalID != "new-eval" || rc.provenVendor != "anthropic" || rc.provenModel != "claude-haiku-4-5" {
		t.Fatalf("expected MarkProven with the winning derivation, got eval=%q vendor=%q model=%q", rc.provenEvalID, rc.provenVendor, rc.provenModel)
	}
}

func TestFinishRoutingSweepRun_DismissesOnlyAfterAllRunsDoneWithNoProof(t *testing.T) {
	rc := &fakeRoutingCandidateStore{sweepTotal: 2, stateFound: true} // 2 runs expected total
	routing := fakeSkillRoutingStore{}                                // nothing passes
	s := &server{logger: quietLogger(), routingCandidates: rc, skillRouting: routing}

	// First of two runs completes — must NOT dismiss yet.
	s.finishRoutingSweepRun(context.Background(), SilverEvalArgs{
		SkillID: "s1", CollectiveID: "c1", RunKind: "routing", RoutingCandidateID: "cand-1",
	})
	if rc.statusSet == "dismissed" {
		t.Fatalf("must not dismiss before every sweep run is terminal")
	}

	// Second (final) run completes with still no proof — now dismiss w/ cool-off.
	s.finishRoutingSweepRun(context.Background(), SilverEvalArgs{
		SkillID: "s1", CollectiveID: "c1", RunKind: "routing", RoutingCandidateID: "cand-1",
	})
	if rc.statusSet != "dismissed" || rc.dismissedUntil == nil {
		t.Fatalf("expected dismissed-with-cool-off once every run is terminal and nothing proved, got status=%q until=%v", rc.statusSet, rc.dismissedUntil)
	}
}

func TestFinishRoutingSweepRun_IgnoresNonRoutingCompletions(t *testing.T) {
	rc := &fakeRoutingCandidateStore{}
	s := &server{logger: quietLogger(), routingCandidates: rc, skillRouting: fakeSkillRoutingStore{}}
	// RoutingCandidateID empty — a plain Silver/Gold run, not a routing sweep.
	s.finishRoutingSweepRun(context.Background(), SilverEvalArgs{SkillID: "s1", CollectiveID: "c1", RunKind: "silver"})
	if rc.sweepDone != 0 || rc.statusSet != "" {
		t.Fatalf("a non-routing completion must never touch candidate state")
	}
}

// ---- detectRoutingCandidate (§3 trigger orchestration) ----------------------

func TestDetectRoutingCandidate_ColdSkillNeverCreatesARow(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		windowCalls: 1, windowCost: 0.01, // a couple of cents over 30d — cold
		curVendor: "anthropic", curModel: "claude-opus-4-8", curRate: 30, curFound: true,
	}
	s := &server{logger: quietLogger(), routingCandidates: rc, llmDispatch: fakeLLMDispatchStore{
		models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5", InputPerMTok: 1, OutputPerMTok: 5, Priced: true}},
	}}
	s.detectRoutingCandidate(context.Background(), routingSkillRef{SkillID: "s1", CollectiveID: "c1", NCases: 5}, time.Now().Add(-routingCandidateWindow))
	if rc.upsertID != "" && rc.upserted.SkillID != "" {
		t.Fatalf("a cold skill must never upsert a candidate row, got upsert=%+v", rc.upserted)
	}
}

func TestDetectRoutingCandidate_HotSkillCreatesAndSuggests(t *testing.T) {
	rc := &fakeRoutingCandidateStore{
		windowCalls: 1000, windowCost: 500, // hot: $500/30d
		curVendor: "anthropic", curModel: "claude-opus-4-8", curRate: 30, curFound: true,
		stateFound: true, workspaceID: "ws1", ownerFound: true, ownerPartnerID: "owner-1",
	}
	s := &server{logger: quietLogger(), routingCandidates: rc, llmDispatch: fakeLLMDispatchStore{
		models: []LLMModel{{Vendor: "anthropic", Model: "claude-haiku-4-5", InputPerMTok: 1, OutputPerMTok: 5, Priced: true}},
	}}
	s.detectRoutingCandidate(context.Background(), routingSkillRef{SkillID: "s1", CollectiveID: "c1", NCases: 5}, time.Now().Add(-routingCandidateWindow))
	if rc.upserted.SkillID != "s1" {
		t.Fatalf("expected a candidate row upserted for the hot skill, got %+v", rc.upserted)
	}
	if rc.statusSet != "suggested" {
		t.Fatalf("expected the candidate transitioned to 'suggested', got %q", rc.statusSet)
	}
	if len(rc.notified) != 1 {
		t.Fatalf("expected one suggestion notification, got %v", rc.notified)
	}
}
