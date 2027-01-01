package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// ---- fakes ------------------------------------------------------------------

type fakeGoldStore struct {
	hasSilver    bool
	hasSilverErr error

	enrollErr error
	enrolled  struct {
		skillID, collectiveID, enrolledBy string
		cadenceDays, spendCapCents        int
		targets                           []goldTargetInput
	}

	enrollment goldEnrollment
	targets    []goldTarget
	found      bool
	getErr     error

	patch    goldPatchRequest
	patchErr error

	unenrolled  bool
	unenrollErr error

	addedVendor, addedModel string
	addTargetID             string
	addTargetErr            error

	removedTargetID string
	removeErr       error

	due    []dueTarget
	dueErr error

	hashes    map[string]string
	hashFound map[string]bool
	hashErr   error

	skipped []string
	skipErr error

	marked  []string
	markErr error

	retried    []time.Duration
	retryErr   error
	comparedTo string

	spendCents map[string]int
	spendErr   error

	prevRate   float64
	prevStatus string
	prevDetail string
	regressed  map[string]string // run id -> marker
	markRegErr error
	prevFound  bool
	prevErr    error

	notified []string
	// notifiedTo is who each of them went to.
	notifiedTo []string
	notifyErr  error

	getTarget    dueTarget
	getTargetOK  bool
	getTargetErr error

	// modelCatalogue, when non-nil, gates ModelExists to only these
	// "vendor|model" pairs; nil means every model exists (permissive default
	// for tests that don't care about catalogue validation).
	modelCatalogue map[string]bool

	// lostWrite are the members who hold no permission; everyone else holds
	// every permission asked for.
	lostWrite map[string]bool
	permErr   error
	raiser    string
	enroller  string
}

func (f *fakeGoldStore) HasPassingSilver(context.Context, string, string) (bool, error) {
	return f.hasSilver, f.hasSilverErr
}
func (f *fakeGoldStore) GetEnrollment(context.Context, string, string) (goldEnrollment, []goldTarget, bool, error) {
	return f.enrollment, f.targets, f.found, f.getErr
}
func (f *fakeGoldStore) Enroll(_ context.Context, skillID, collectiveID, enrolledBy string, cadenceDays, spendCapCents int, targets []goldTargetInput) error {
	f.enrolled.skillID, f.enrolled.collectiveID, f.enrolled.enrolledBy = skillID, collectiveID, enrolledBy
	f.enrolled.cadenceDays, f.enrolled.spendCapCents, f.enrolled.targets = cadenceDays, spendCapCents, targets
	return f.enrollErr
}
func (f *fakeGoldStore) PatchEnrollment(_ context.Context, _, _ string, patch goldPatchRequest, raiser string) error {
	f.patch, f.raiser = patch, raiser
	return f.patchErr
}
func (f *fakeGoldStore) Unenroll(context.Context, string, string) error {
	f.unenrolled = true
	return f.unenrollErr
}
func (f *fakeGoldStore) HasPermission(_ context.Context, _, partnerID, _, _, _ string) (bool, error) {
	return !f.lostWrite[partnerID], f.permErr
}
func (f *fakeGoldStore) AddTarget(_ context.Context, _, _, vendor, model, enroller string) (string, error) {
	f.addedVendor, f.addedModel, f.enroller = vendor, model, enroller
	return f.addTargetID, f.addTargetErr
}
func (f *fakeGoldStore) RemoveTarget(_ context.Context, _, _, targetID string) error {
	f.removedTargetID = targetID
	return f.removeErr
}
func (f *fakeGoldStore) DueTargets(context.Context, time.Time) ([]dueTarget, error) {
	return f.due, f.dueErr
}
func (f *fakeGoldStore) GetTarget(context.Context, string, string, string) (dueTarget, bool, error) {
	return f.getTarget, f.getTargetOK, f.getTargetErr
}
func (f *fakeGoldStore) ModelExists(_ context.Context, vendor, model string) (bool, error) {
	if f.modelCatalogue == nil {
		return true, nil
	}
	return f.modelCatalogue[vendor+"|"+model], nil
}
func (f *fakeGoldStore) SkillContentHash(_ context.Context, skillID, _ string) (string, bool, error) {
	return f.hashes[skillID], f.hashFound[skillID], f.hashErr
}
func (f *fakeGoldStore) MarkTargetSkipped(_ context.Context, targetID, _, _, _, _, _ string, _ int) error {
	f.skipped = append(f.skipped, targetID)
	return f.skipErr
}
func (f *fakeGoldStore) MarkTargetRun(_ context.Context, targetID, _ string, _ int) error {
	f.marked = append(f.marked, targetID)
	return f.markErr
}
func (f *fakeGoldStore) RetryTargetLater(_ context.Context, _ string, after time.Duration) error {
	f.retried = append(f.retried, after)
	return f.retryErr
}
func (f *fakeGoldStore) GoldSpendCents(_ context.Context, skillID string, _ time.Time) (int, error) {
	return f.spendCents[skillID], f.spendErr
}
func (f *fakeGoldStore) PreviousGoldPassRate(_ context.Context, _, _, _, currentRunID string) (float64, string, string, bool, error) {
	f.comparedTo = currentRunID
	return f.prevRate, f.prevStatus, f.prevDetail, f.prevFound, f.prevErr
}
func (f *fakeGoldStore) MarkRunRegressed(_ context.Context, runID, marker string) error {
	if f.regressed == nil {
		f.regressed = map[string]string{}
	}
	f.regressed[runID] = marker
	return f.markRegErr
}
func (f *fakeGoldStore) NotifyPartner(_ context.Context, _, partnerID, notificationType, _ string) error {
	f.notifiedTo = append(f.notifiedTo, partnerID)
	f.notified = append(f.notified, notificationType)
	return f.notifyErr
}

// ---- goldRegressed (pure) -----------------------------------------------------

func TestGoldRegressed(t *testing.T) {
	cases := []struct {
		name                 string
		prevRate, currRate   float64
		prevStatus, currStat string
		want                 bool
	}{
		{"no change", 0.9, 0.9, "passed", "passed", false},
		{"small drop under delta", 0.9, 0.8, "passed", "passed", false},
		{"drop at delta boundary", 0.9, 0.75, "passed", "passed", true},
		{"big drop", 0.9, 0.5, "passed", "passed", true},
		{"passed to failed, rate steady", 0.9, 0.85, "passed", "failed", true},
		{"never passed before", 0.5, 0.4, "failed", "failed", false},
		{"improved", 0.5, 0.9, "passed", "passed", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := goldRegressed(c.prevRate, c.currRate, c.prevStatus, c.currStat)
			if got != c.want {
				t.Errorf("goldRegressed(%v,%v,%q,%q) = %v, want %v", c.prevRate, c.currRate, c.prevStatus, c.currStat, got, c.want)
			}
		})
	}
}

// ---- handlers -----------------------------------------------------------------

func goldServer(gold goldStore) *server {
	return allowSkill(&server{logger: quietLogger(), collectives: happyResolver(), gold: gold})
}

func goldReq(method, path, body, skillID string) *http.Request {
	return ctxReq(method, path, body, vCaller, vSlug, map[string]string{"id": skillID})
}

func TestHandleGoldEnroll_RequiresTargets(t *testing.T) {
	f := &fakeGoldStore{hasSilver: true}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/enroll", `{"targets":[]}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldEnroll(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleGoldEnroll_RequiresPassingSilver(t *testing.T) {
	f := &fakeGoldStore{hasSilver: false}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/enroll",
		`{"targets":[{"vendor":"anthropic","model":"claude-sonnet-5"}]}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldEnroll(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleGoldEnroll_Success(t *testing.T) {
	f := &fakeGoldStore{hasSilver: true, found: true, enrollment: goldEnrollment{SkillID: vUUID}}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/enroll",
		`{"targets":[{"vendor":"anthropic","model":"claude-sonnet-5"},{"vendor":"openai","model":"gpt-5"}],"cadence_days":14,"spend_cap_cents":1000}`,
		vUUID)
	w := httptest.NewRecorder()
	s.handleGoldEnroll(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body=%s", w.Code, w.Body.String())
	}
	if len(f.enrolled.targets) != 2 {
		t.Errorf("expected 2 targets passed to Enroll, got %d", len(f.enrolled.targets))
	}
	if f.enrolled.cadenceDays != 14 || f.enrolled.spendCapCents != 1000 {
		t.Errorf("cadence/cap not passed through: %+v", f.enrolled)
	}
}

func TestHandleGoldStatus_NotEnrolled(t *testing.T) {
	f := &fakeGoldStore{found: false}
	s := goldServer(f)
	req := goldReq(http.MethodGet, "/v1/skills/s1/gold", "", vUUID)
	w := httptest.NewRecorder()
	s.handleGoldStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var got goldStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Enrollment != nil {
		t.Error("expected no enrollment in body")
	}
}

func TestHandleGoldStatus_Found(t *testing.T) {
	f := &fakeGoldStore{found: true, enrollment: goldEnrollment{SkillID: vUUID, CadenceDays: 7},
		targets: []goldTarget{{ID: "t1", Vendor: "anthropic", Model: "claude-sonnet-4-6"}}}
	s := goldServer(f)
	req := goldReq(http.MethodGet, "/v1/skills/s1/gold", "", vUUID)
	w := httptest.NewRecorder()
	s.handleGoldStatus(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", w.Code)
	}
	var got goldStatus
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Enrollment == nil || len(got.Targets) != 1 {
		t.Errorf("expected enrollment + 1 target, got %+v", got)
	}
}

func TestHandleGoldPatch(t *testing.T) {
	f := &fakeGoldStore{found: true, enrollment: goldEnrollment{SkillID: vUUID}}
	s := goldServer(f)
	req := goldReq(http.MethodPatch, "/v1/skills/s1/gold/enroll", `{"paused":true,"cadence_days":14}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldPatch(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if f.patch.CadenceDays == nil || *f.patch.CadenceDays != 14 {
		t.Errorf("expected cadence_days=14 passed through, got %+v", f.patch)
	}
	if f.patch.Paused == nil || !*f.patch.Paused {
		t.Errorf("expected paused=true passed through, got %+v", f.patch)
	}
}

func TestHandleGoldPatch_BadBody(t *testing.T) {
	f := &fakeGoldStore{}
	s := goldServer(f)
	req := goldReq(http.MethodPatch, "/v1/skills/s1/gold/enroll", `not json`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldPatch(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleGoldUnenroll(t *testing.T) {
	f := &fakeGoldStore{}
	s := goldServer(f)
	req := goldReq(http.MethodDelete, "/v1/skills/s1/gold/enroll", "", vUUID)
	w := httptest.NewRecorder()
	s.handleGoldUnenroll(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if !f.unenrolled {
		t.Error("expected Unenroll to be called")
	}
}

func TestHandleGoldAddTarget_Success(t *testing.T) {
	f := &fakeGoldStore{addTargetID: "t2", modelCatalogue: map[string]bool{"openai|gpt-5.4": true}}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/targets", `{"vendor":"openai","model":"gpt-5.4"}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldAddTarget(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body=%s", w.Code, w.Body.String())
	}
	if f.addedVendor != "openai" || f.addedModel != "gpt-5.4" {
		t.Errorf("expected vendor/model passed through, got %s/%s", f.addedVendor, f.addedModel)
	}
}

func TestHandleGoldAddTarget_MissingFields(t *testing.T) {
	f := &fakeGoldStore{}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/targets", `{"vendor":"openai"}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldAddTarget(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", w.Code)
	}
}

func TestHandleGoldRemoveTarget(t *testing.T) {
	f := &fakeGoldStore{}
	s := goldServer(f)
	req := goldReq(http.MethodDelete, "/v1/skills/s1/gold/targets/t1", "", vUUID)
	req.SetPathValue("target_id", "t1")
	w := httptest.NewRecorder()
	s.handleGoldRemoveTarget(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
	if f.removedTargetID != "t1" {
		t.Errorf("expected target t1 removed, got %q", f.removedTargetID)
	}
}

// ---- runGoldSweep ---------------------------------------------------------

func sweepServer(gold *fakeGoldStore, silver *fakeSilverStore, jobs *fakeEvalJobs) *server {
	return &server{logger: quietLogger(), gold: gold, silver: silver, evalJobs: jobs,
		routingCandidates: &fakeRoutingCandidateStore{stateFound: true, workspaceID: accessWorkspace}}
}

func TestRunGoldSweep_UnchangedSkipsForFree(t *testing.T) {
	gold := &fakeGoldStore{
		due: []dueTarget{{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller,
			Vendor: "anthropic", Model: "claude-sonnet-5", CadenceDays: 7, SpendCapCents: 500, LastHash: "same"}},
		hashes:    map[string]string{vUUID: "same"},
		hashFound: map[string]bool{vUUID: true},
	}
	silver := &fakeSilverStore{}
	jobs := &fakeEvalJobs{}
	s := sweepServer(gold, silver, jobs)

	if err := s.runGoldSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(gold.skipped) != 1 || gold.skipped[0] != "t1" {
		t.Errorf("expected target t1 marked skipped, got %v", gold.skipped)
	}
	if len(jobs.enqueued) != 0 {
		t.Errorf("unchanged content must not enqueue a run, got %d", len(jobs.enqueued))
	}
}

func TestRunGoldSweep_ChangedEnqueuesRun(t *testing.T) {
	gold := &fakeGoldStore{
		due: []dueTarget{{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller,
			Vendor: "anthropic", Model: "claude-sonnet-5", CadenceDays: 7, SpendCapCents: 500, LastHash: "old"}},
		hashes:     map[string]string{vUUID: "new"},
		hashFound:  map[string]bool{vUUID: true},
		spendCents: map[string]int{vUUID: 0},
	}
	silver := &fakeSilverStore{insertID: "run-1"}
	jobs := &fakeEvalJobs{}
	s := sweepServer(gold, silver, jobs)

	if err := s.runGoldSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(gold.skipped) != 0 {
		t.Errorf("changed content must not skip, got skipped=%v", gold.skipped)
	}
	if len(jobs.enqueued) != 1 {
		t.Fatalf("expected 1 enqueued run, got %d", len(jobs.enqueued))
	}
	got := jobs.enqueued[0]
	if got.RunKind != "gold" || got.TargetVendor != "anthropic" || got.TargetModel != "claude-sonnet-5" || got.GoldTargetID != "t1" || got.GoldContentHash != "new" {
		t.Errorf("enqueued args = %+v, want gold run pinned to the due target", got)
	}
}

func TestRunGoldSweep_OverCapSkipsAndNotifies(t *testing.T) {
	gold := &fakeGoldStore{
		due: []dueTarget{{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller,
			Vendor: "anthropic", Model: "claude-sonnet-5", CadenceDays: 7, SpendCapCents: 500, LastHash: "old"}},
		hashes:     map[string]string{vUUID: "new"},
		hashFound:  map[string]bool{vUUID: true},
		spendCents: map[string]int{vUUID: 600},
	}
	silver := &fakeSilverStore{}
	jobs := &fakeEvalJobs{}
	s := sweepServer(gold, silver, jobs)

	if err := s.runGoldSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(jobs.enqueued) != 0 {
		t.Errorf("over-cap target must not enqueue a run, got %d", len(jobs.enqueued))
	}
	if len(gold.notified) != 1 || gold.notified[0] != "skill.gold.cap_reached" {
		t.Errorf("expected a cap_reached notification, got %v", gold.notified)
	}
}

// ---- handleGoldSweepNow (token-gated internal endpoint) -----------------------

func sweepNowReq(token string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/v1/internal/gold-sweep", nil)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestHandleGoldSweepNow_TokenDisabled(t *testing.T) {
	s := &server{logger: quietLogger(), gold: &fakeGoldStore{}}
	w := httptest.NewRecorder()
	s.handleGoldSweepNow(w, sweepNowReq("anything"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (disabled)", w.Code)
	}
}

func TestHandleGoldSweepNow_WrongToken(t *testing.T) {
	s := &server{logger: quietLogger(), gold: &fakeGoldStore{}, goldSweepToken: "secret"}
	w := httptest.NewRecorder()
	s.handleGoldSweepNow(w, sweepNowReq("wrong"))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 (wrong token)", w.Code)
	}
}

func TestHandleGoldSweepNow_CorrectTokenRunsSweep(t *testing.T) {
	gold := &fakeGoldStore{}
	silver := &fakeSilverStore{}
	jobs := &fakeEvalJobs{}
	s := &server{logger: quietLogger(), gold: gold, silver: silver, evalJobs: jobs, goldSweepToken: "secret"}
	w := httptest.NewRecorder()
	s.handleGoldSweepNow(w, sweepNowReq("secret"))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", w.Code, w.Body.String())
	}
}

// ---- catalogue validation on enroll/add-target --------------------------------

func TestHandleGoldEnroll_RejectsUnknownModel(t *testing.T) {
	f := &fakeGoldStore{hasSilver: true, modelCatalogue: map[string]bool{"anthropic|claude-sonnet-4-6": true}}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/enroll",
		`{"targets":[{"vendor":"anthropic","model":"made-up-model"}]}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldEnroll(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "model catalogue") {
		t.Errorf("expected a catalogue-related error, got: %s", w.Body.String())
	}
}

func TestHandleGoldEnroll_AcceptsCatalogueModel(t *testing.T) {
	f := &fakeGoldStore{hasSilver: true, found: true,
		modelCatalogue: map[string]bool{"anthropic|claude-sonnet-4-6": true}}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/enroll",
		`{"targets":[{"vendor":"anthropic","model":"claude-sonnet-4-6"}]}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldEnroll(w, req)
	if w.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201, body=%s", w.Code, w.Body.String())
	}
}

func TestHandleGoldAddTarget_RejectsUnknownModel(t *testing.T) {
	f := &fakeGoldStore{modelCatalogue: map[string]bool{}}
	s := goldServer(f)
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/targets",
		`{"vendor":"openai","model":"not-a-real-model"}`, vUUID)
	w := httptest.NewRecorder()
	s.handleGoldAddTarget(w, req)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400, body=%s", w.Code, w.Body.String())
	}
}

// ---- handleGoldRunTargetNow ----------------------------------------------------

func TestHandleGoldRunTargetNow_Success(t *testing.T) {
	gold := &fakeGoldStore{
		getTarget: dueTarget{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller,
			Vendor: "anthropic", Model: "claude-sonnet-4-6", SpendCapCents: 500},
		getTargetOK: true,
		hashes:      map[string]string{vUUID: "current-hash"},
		hashFound:   map[string]bool{vUUID: true},
		spendCents:  map[string]int{vUUID: 0},
	}
	silver := &fakeSilverStore{insertID: "run-1"}
	jobs := &fakeEvalJobs{}
	s := allowSkill(&server{logger: quietLogger(), collectives: happyResolver(), gold: gold, silver: silver, evalJobs: jobs,
		llm: nopLLM, llmDispatch: scopedKeys{collective: "a-key"},
		evalLoader: fakeEvalLoader{ok: true, data: evalSkillData{ID: vUUID, Evals: json.RawMessage(failSuite)}}})
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/targets/t1/run", "", vUUID)
	req.SetPathValue("target_id", "t1")
	w := httptest.NewRecorder()
	s.handleGoldRunTargetNow(w, withCode(s, req, "tier=gold&target_id="+goldTargetID))
	if w.Code != http.StatusAccepted {
		t.Fatalf("status = %d, want 202, body=%s", w.Code, w.Body.String())
	}
	if len(jobs.enqueued) != 1 || jobs.enqueued[0].RunKind != "gold" {
		t.Errorf("expected one gold run enqueued, got %+v", jobs.enqueued)
	}
}

func TestHandleGoldRunTargetNow_NotFound(t *testing.T) {
	s := allowSkill(&server{logger: quietLogger(), collectives: happyResolver(), gold: &fakeGoldStore{getTargetOK: false}})
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/targets/missing/run", "", vUUID)
	req.SetPathValue("target_id", "missing")
	w := httptest.NewRecorder()
	s.handleGoldRunTargetNow(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", w.Code)
	}
}

func TestHandleGoldRunTargetNow_OverCapRefuses(t *testing.T) {
	gold := &fakeGoldStore{
		getTarget: dueTarget{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller,
			Vendor: "anthropic", Model: "claude-sonnet-4-6", SpendCapCents: 100},
		getTargetOK: true,
		hashes:      map[string]string{vUUID: "current-hash"},
		hashFound:   map[string]bool{vUUID: true},
		spendCents:  map[string]int{vUUID: 100},
	}
	jobs := &fakeEvalJobs{}
	s := allowSkill(&server{logger: quietLogger(), collectives: happyResolver(), gold: gold, silver: &fakeSilverStore{}, evalJobs: jobs})
	req := goldReq(http.MethodPost, "/v1/skills/s1/gold/targets/t1/run", "", vUUID)
	req.SetPathValue("target_id", "t1")
	w := httptest.NewRecorder()
	s.handleGoldRunTargetNow(w, req)
	if w.Code != http.StatusConflict {
		t.Fatalf("status = %d, want 409, body=%s", w.Code, w.Body.String())
	}
	if len(jobs.enqueued) != 0 {
		t.Error("must not enqueue a run over the spend cap")
	}
}

// ---- runGoldSweep additional branches ------------------------------------------

func TestRunGoldSweep_SkillGoneSkipsQuietly(t *testing.T) {
	gold := &fakeGoldStore{
		due: []dueTarget{{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", EnrolledBy: vCaller,
			Vendor: "anthropic", Model: "claude-sonnet-4-6", CadenceDays: 7, SpendCapCents: 500}},
		hashFound: map[string]bool{}, // found=false for every skill id
	}
	s := sweepServer(gold, &fakeSilverStore{}, &fakeEvalJobs{})
	if err := s.runGoldSweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(gold.skipped) != 0 || len(gold.notified) != 0 {
		t.Errorf("a gone skill should be left alone, got skipped=%v notified=%v", gold.skipped, gold.notified)
	}
}

func TestGoldSweepInterval_DefaultAndOverride(t *testing.T) {
	if got := goldSweepInterval(); got != time.Hour {
		t.Errorf("default = %v, want 1h", got)
	}
	t.Setenv("GOLD_SWEEP_INTERVAL_SECONDS", "5")
	if got := goldSweepInterval(); got != 5*time.Second {
		t.Errorf("override = %v, want 5s", got)
	}
	t.Setenv("GOLD_SWEEP_INTERVAL_SECONDS", "not-a-number")
	if got := goldSweepInterval(); got != time.Hour {
		t.Errorf("invalid override should fall back to 1h, got %v", got)
	}
}

// ---- finishGoldRun --------------------------------------------------------------

func TestFinishGoldRun_FirstRunNoRegressionCheck(t *testing.T) {
	gold := &fakeGoldStore{prevFound: false}
	s := &server{logger: quietLogger(), gold: gold}
	args := SilverEvalArgs{SkillID: vUUID, CollectiveID: "c-uuid", CallerID: vCaller,
		TargetVendor: "anthropic", TargetModel: "claude-sonnet-4-6", GoldTargetID: "t1", GoldContentHash: "h1"}
	s.finishGoldRun(context.Background(), args, 0.9, "passed")
	if len(gold.marked) != 1 || gold.marked[0] != "t1" {
		t.Errorf("expected target t1 marked run, got %v", gold.marked)
	}
	if len(gold.notified) != 0 {
		t.Errorf("first run has nothing to regress from, expected no notify, got %v", gold.notified)
	}
}

func TestFinishGoldRun_RegressionNotifies(t *testing.T) {
	gold := &fakeGoldStore{prevFound: true, prevRate: 0.9, prevStatus: "passed"}
	s := &server{logger: quietLogger(), gold: gold}
	args := SilverEvalArgs{SkillID: vUUID, CollectiveID: "c-uuid", CallerID: vCaller,
		TargetVendor: "anthropic", TargetModel: "claude-sonnet-4-6", GoldTargetID: "t1", GoldContentHash: "h2"}
	s.finishGoldRun(context.Background(), args, 0.3, "failed")
	if len(gold.notified) != 1 || gold.notified[0] != "skill.gold.regressed" {
		t.Errorf("expected a regression notification, got %v", gold.notified)
	}
}

func TestFinishGoldRun_NoRegressionNoNotify(t *testing.T) {
	gold := &fakeGoldStore{prevFound: true, prevRate: 0.9, prevStatus: "passed"}
	s := &server{logger: quietLogger(), gold: gold}
	args := SilverEvalArgs{SkillID: vUUID, CollectiveID: "c-uuid", CallerID: vCaller,
		TargetVendor: "anthropic", TargetModel: "claude-sonnet-4-6", GoldTargetID: "t1", GoldContentHash: "h3"}
	s.finishGoldRun(context.Background(), args, 0.88, "passed")
	if len(gold.notified) != 0 {
		t.Errorf("small drop under threshold should not notify, got %v", gold.notified)
	}
}

// The flag is read from the latest scored run's detail, so each run here is
// given the one before it, as the store would.
func TestFinishGoldRun_RegressedFlagHoldsUntilRecovery(t *testing.T) {
	gold := &fakeGoldStore{prevFound: true, prevRate: 0.9, prevStatus: "passed"}
	s := &server{logger: quietLogger(), gold: gold}
	runs := []struct {
		id        string
		rate      float64
		status    string
		regressed bool
		alerts    int // total sent so far
	}{
		{"drop", 0.5, "failed", true, 1},
		{"still-low", 0.5, "failed", true, 1},
		{"part-way", 0.7, "passed", true, 1},
		{"recovered", 0.85, "passed", false, 1},
		{"steady", 0.85, "passed", false, 1},
		{"dropped-again", 0.6, "passed", true, 2},
	}
	for _, r := range runs {
		s.finishGoldRun(context.Background(), SilverEvalArgs{RunID: r.id, SkillID: vUUID, GoldTargetID: "t1"}, r.rate, r.status)
		marker, marked := gold.regressed[r.id]
		if marked != r.regressed {
			t.Errorf("%s: regressed = %v, want %v", r.id, marked, r.regressed)
		}
		if len(gold.notified) != r.alerts {
			t.Errorf("%s: alerts = %d, want %d", r.id, len(gold.notified), r.alerts)
		}
		gold.prevRate, gold.prevStatus, gold.prevDetail = r.rate, r.status, marker
	}
}

// A pass that turns into a fail is a regression even at the same rate.
func TestFinishGoldRun_StatusFlipMarksUntilPassing(t *testing.T) {
	gold := &fakeGoldStore{prevFound: true, prevRate: 0.9, prevStatus: "passed", markRegErr: errors.New("boom")}
	s := &server{logger: quietLogger(), gold: gold}
	s.finishGoldRun(context.Background(), SilverEvalArgs{RunID: "flip"}, 0.9, "failed")
	if gold.regressed["flip"] != "regressed:0.9:passed" {
		t.Errorf("marker = %q", gold.regressed["flip"])
	}
	// A failed marker write must not stop the alert.
	if len(gold.notified) != 1 {
		t.Errorf("alerts = %v, want one", gold.notified)
	}
}

func TestParseGoldRegressedMarker(t *testing.T) {
	rate, status, ok := parseGoldRegressedMarker(goldRegressedMarker(0.875, "passed"))
	if !ok || rate != 0.875 || status != "passed" {
		t.Errorf("round trip = %v %q %v", rate, status, ok)
	}
	for _, detail := range []string{"", "unchanged since last run", "regressed:", "regressed:x:passed"} {
		if _, _, ok := parseGoldRegressedMarker(detail); ok {
			t.Errorf("%q should not parse", detail)
		}
	}
}

func TestTargetCadenceDaysOrDefault(t *testing.T) {
	gold := &fakeGoldStore{found: true, enrollment: goldEnrollment{CadenceDays: 21}}
	s := &server{logger: quietLogger(), gold: gold}
	got := targetCadenceDaysOrDefault(context.Background(), s, SilverEvalArgs{SkillID: vUUID, CollectiveID: "c-uuid"})
	if got != 21 {
		t.Errorf("expected 21, got %d", got)
	}

	miss := &fakeGoldStore{found: false}
	s2 := &server{logger: quietLogger(), gold: miss}
	if got := targetCadenceDaysOrDefault(context.Background(), s2, SilverEvalArgs{}); got != 7 {
		t.Errorf("expected default 7 on a miss, got %d", got)
	}
}
