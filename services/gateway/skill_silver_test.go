package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// ---- fakes ------------------------------------------------------------------

type fakeSilverStore struct {
	runSkillID string // skill the stored run belongs to; empty matches any
	evals      json.RawMessage
	evalsOK    bool
	getErr     error
	saveOK     bool
	saveErr    error
	savedRaw   json.RawMessage
	insertID   string
	insertErr  error
	insertRow  silverRunRow
	statuses   []string
	completed  []completion
	cases      []evalCaseRow
	runs       []runListItem
	run        runDetail
	runOK      bool
	runCases   []caseDetail

	collT     float64
	collMin   int
	collFound bool
	partT     float64
	partFound bool

	siblings []string

	partAsked string // whose threshold was last read
}

type completion struct {
	status        string
	vendor, model string
	contentHash   string
	modelPinned   bool
	bench         json.RawMessage
}

func (f *fakeSilverStore) GetEvalsJSON(_ context.Context, _, _ string) (json.RawMessage, bool, error) {
	return f.evals, f.evalsOK, f.getErr
}
func (f *fakeSilverStore) SaveEvalsJSON(_ context.Context, _, _ string, raw json.RawMessage) (bool, error) {
	f.savedRaw = raw
	return f.saveOK, f.saveErr
}
func (f *fakeSilverStore) InsertSilverRun(_ context.Context, row silverRunRow) (string, error) {
	f.insertRow = row
	return f.insertID, f.insertErr
}
func (f *fakeSilverStore) UpdateRunStatus(_ context.Context, _, status string) error {
	f.statuses = append(f.statuses, status)
	return nil
}
func (f *fakeSilverStore) CompleteRun(_ context.Context, _, status, vendor, model, contentHash string, modelPinned bool, bench json.RawMessage) error {
	f.completed = append(f.completed, completion{status: status, vendor: vendor, model: model, contentHash: contentHash, modelPinned: modelPinned, bench: bench})
	return nil
}
func (f *fakeSilverStore) InsertEvalCase(_ context.Context, _ string, c evalCaseRow) error {
	f.cases = append(f.cases, c)
	return nil
}
func (f *fakeSilverStore) ListRuns(_ context.Context, _, _ string) ([]runListItem, error) {
	return f.runs, nil
}
func (f *fakeSilverStore) GetRun(_ context.Context, skillID, _, _ string) (runDetail, bool, error) {
	if f.runSkillID != "" && skillID != f.runSkillID {
		return runDetail{}, false, nil
	}
	return f.run, f.runOK, nil
}
func (f *fakeSilverStore) GetRunCases(_ context.Context, _ string) ([]caseDetail, error) {
	return f.runCases, nil
}
func (f *fakeSilverStore) CollectiveEvalSettings(_ context.Context, _ string) (float64, int, bool, error) {
	return f.collT, f.collMin, f.collFound, nil
}
func (f *fakeSilverStore) PartnerEvalSettings(_ context.Context, partnerID string) (float64, bool, error) {
	f.partAsked = partnerID
	return f.partT, f.partFound, nil
}
func (f *fakeSilverStore) LoadSiblingDescriptions(_ context.Context, _, _ string) ([]string, error) {
	return f.siblings, nil
}

type fakeEvalJobs struct {
	enqueued []SilverEvalArgs
	err      error
}

func (f *fakeEvalJobs) enqueueSilver(_ context.Context, a SilverEvalArgs) error {
	f.enqueued = append(f.enqueued, a)
	return f.err
}

func silverServer(silver silverStore, jobs evalJobEnqueuer) *server {
	return allowSkill(&server{
		logger:      quietLogger(),
		collectives: happyResolver(),
		silver:      silver,
		evalJobs:    jobs,
		// Preflight's working-copy read misses (so it is skipped); the
		// freeze before the run succeeds.
		evalLoader: fakeEvalLoader{ok: false, frozen: &evalSkillData{VersionID: "v-frozen", ContentHash: "h-frozen"}},
		llm:        nopLLM,
		nativeCap:  fakeCap{allowed: true},
		outbox:     &fakeOutboxStore{},
	})
}

// loadableSkill is a skill an estimate can be made from, which also freezes.
var loadableSkill = fakeEvalLoader{
	ok: true, data: evalSkillData{ID: vUUID, Name: "greeter", Body: "Reply warmly."},
	frozen: &evalSkillData{VersionID: "v-frozen", ContentHash: "h-frozen"},
}

// keyedLLM has a platform key, so a submit is not refused for want of one.
var keyedLLM = &LLMClient{APIKey: "plat"}

func silverReq(method, path, body, skillID string) *http.Request {
	return ctxReq(method, path, body, vCaller, vSlug, map[string]string{"id": skillID})
}

// ---- pure logic -------------------------------------------------------------
//
// Fixture validation, deterministic checks, the judge, and grade aggregation
// are covered in services/gateway/internal/evals (ADR-0178 Part 2 Slice A) —
// TestValidateEvals, TestRunChecks, TestParseJudgeAndAssertionResults,
// TestGradeAndAggregate, TestRunnableCases, TestJudgePrompt, TestIsTerminal.

func TestSilverGrade(t *testing.T) {
	pass := benchmark{WithSkill: legSummary{PassRate: 0.8}, WithoutSkill: legSummary{PassRate: 0.3}}
	if silverGrade(pass, 0.6, nil) != "passed" {
		t.Error("0.8 ≥ 0.6 and beats baseline → passed")
	}
	belowFloor := benchmark{WithSkill: legSummary{PassRate: 0.5}, WithoutSkill: legSummary{PassRate: 0.1}}
	if silverGrade(belowFloor, 0.6, nil) != "failed" {
		t.Error("below threshold → failed")
	}
	regression := benchmark{WithSkill: legSummary{PassRate: 0.7}, WithoutSkill: legSummary{PassRate: 0.9}}
	if silverGrade(regression, 0.6, nil) != "failed" {
		t.Error("regression vs baseline → failed")
	}
	// trigger gate: pass rate ok but trigger failed → overall failed.
	trigFailed := &triggerSummary{Score: 0.4, Passed: false}
	if silverGrade(pass, 0.6, trigFailed) != "failed" {
		t.Error("trigger gate failed → overall failed")
	}
	// trigger gate: pass rate ok and trigger passed → overall passed.
	trigPassed := &triggerSummary{Score: 0.9, Passed: true}
	if silverGrade(pass, 0.6, trigPassed) != "passed" {
		t.Error("trigger gate passed → overall passed")
	}
}

func TestSilverPassThreshold(t *testing.T) {
	// no settings → platform default floor.
	a, f := silverPassThreshold(0, false, 0, false)
	if a != defaultSilverThreshold || f != defaultSilverThreshold {
		t.Errorf("default = %v/%v", a, f)
	}
	// partner raises above the collective floor.
	a, f = silverPassThreshold(0.6, true, 0.8, true)
	if a != 0.8 || f != 0.6 {
		t.Errorf("partner raise = %v (floor %v), want 0.8/0.6", a, f)
	}
	// partner cannot lower below the collective floor.
	a, _ = silverPassThreshold(0.7, true, 0.5, true)
	if a != 0.7 {
		t.Errorf("partner lower must floor at collective: got %v want 0.7", a)
	}
}

func TestSuggestParse(t *testing.T) {
	cases := parseSuggestedCases(`ok: {"cases":[{"prompt":"hi","assertions":["x"]},{"prompt":"yo","assertions":["y"]}]}`)
	if len(cases) != 2 || cases[0].ID != 1 || cases[1].ID != 2 {
		t.Fatalf("parseSuggestedCases ids not backfilled: %+v", cases)
	}
	if got := parseSuggestedCases("garbage"); len(got) != 0 {
		t.Errorf("garbage should yield no cases, got %d", len(got))
	}
}

// ---- handlers ---------------------------------------------------------------

func TestHandleGetEvals(t *testing.T) {
	st := &fakeSilverStore{evals: json.RawMessage(`{"evals":[{"id":1}]}`), evalsOK: true, collT: 0.65, collMin: 2, collFound: true}
	s := silverServer(st, &fakeEvalJobs{})
	rec := httptest.NewRecorder()
	s.handleGetEvals(rec, silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals", "", vUUID))
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if out["threshold"].(float64) != 0.65 {
		t.Errorf("threshold = %v, want 0.65", out["threshold"])
	}
}

func TestHandlePutEvals(t *testing.T) {
	t.Run("valid saves canonical", func(t *testing.T) {
		st := &fakeSilverStore{saveOK: true}
		s := silverServer(st, &fakeEvalJobs{})
		body := `{"evals":{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"no_error"}]}]}}`
		rec := httptest.NewRecorder()
		s.handlePutEvals(rec, silverReq(http.MethodPut, "/v1/skills/"+vUUID+"/evals", body, vUUID))
		if rec.Code != http.StatusOK {
			t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
		}
		if len(st.savedRaw) == 0 {
			t.Error("expected canonical evals saved")
		}
	})
	t.Run("invalid → 400 with case errors", func(t *testing.T) {
		st := &fakeSilverStore{saveOK: true}
		s := silverServer(st, &fakeEvalJobs{})
		body := `{"evals":{"evals":[{"id":1,"prompt":"hi"}]}}`
		rec := httptest.NewRecorder()
		s.handlePutEvals(rec, silverReq(http.MethodPut, "/v1/skills/"+vUUID+"/evals", body, vUUID))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("HTTP %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "case_errors") {
			t.Error("expected per-case errors")
		}
	})
}

func TestHandleSilverRun(t *testing.T) {
	validDoc := json.RawMessage(`{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"no_error"}]}]}`)

	t.Run("no evals → 400", func(t *testing.T) {
		st := &fakeSilverStore{evals: nil, evalsOK: true}
		s := silverServer(st, &fakeEvalJobs{})
		rec := httptest.NewRecorder()
		s.handleSilverRun(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs/silver", "", vUUID))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("HTTP %d, want 400", rec.Code)
		}
	})

	t.Run("min cases enforced → 400", func(t *testing.T) {
		st := &fakeSilverStore{evals: validDoc, evalsOK: true, collFound: true, collT: 0.6, collMin: 5}
		s := silverServer(st, &fakeEvalJobs{})
		rec := httptest.NewRecorder()
		s.handleSilverRun(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs/silver", "", vUUID))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("HTTP %d, want 400", rec.Code)
		}
	})

	t.Run("success → 202 enqueued", func(t *testing.T) {
		st := &fakeSilverStore{evals: validDoc, evalsOK: true, insertID: "run-1"}
		jobs := &fakeEvalJobs{}
		s := silverServer(st, jobs)
		s.llm = keyedLLM
		s.evalLoader = loadableSkill
		rec := httptest.NewRecorder()
		s.handleSilverRun(rec, withCode(s, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs/silver?bypass=1", "", vUUID), "tier=silver"))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("HTTP %d, want 202: %s", rec.Code, rec.Body.String())
		}
		if len(jobs.enqueued) != 1 || jobs.enqueued[0].RunID != "run-1" {
			t.Errorf("expected one enqueued job for run-1, got %+v", jobs.enqueued)
		}
		// The run examines the version frozen at submit (ADR-0186 §2).
		if len(jobs.enqueued) == 1 && jobs.enqueued[0].VersionID != "v-frozen" {
			t.Errorf("enqueued VersionID = %q, want the frozen version", jobs.enqueued[0].VersionID)
		}
		if st.insertRow.AppliedThreshold != defaultSilverThreshold {
			t.Errorf("applied threshold not snapshotted: %v", st.insertRow.AppliedThreshold)
		}
	})

	t.Run("enqueue failure marks run errored", func(t *testing.T) {
		st := &fakeSilverStore{evals: validDoc, evalsOK: true, insertID: "run-2"}
		jobs := &fakeEvalJobs{err: errors.New("queue down")}
		s := silverServer(st, jobs)
		s.llm = keyedLLM
		s.evalLoader = loadableSkill
		rec := httptest.NewRecorder()
		s.handleSilverRun(rec, withCode(s, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs/silver?bypass=1", "", vUUID), "tier=silver"))
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("HTTP %d, want 500", rec.Code)
		}
		if len(st.completed) != 1 || st.completed[0].status != "error" {
			t.Errorf("failed enqueue must mark run errored, got %+v", st.completed)
		}
	})
}

func TestHandleListAndGetRun(t *testing.T) {
	st := &fakeSilverStore{
		runs:     []runListItem{{RunID: "r1", Kind: "silver", Status: "passed"}},
		run:      runDetail{RunID: "r1", Kind: "silver", Status: "passed"},
		runOK:    true,
		runCases: []caseDetail{{CaseID: 2}, {CaseID: 1}},
	}
	s := silverServer(st, &fakeEvalJobs{})

	rec := httptest.NewRecorder()
	s.handleListRuns(rec, silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/runs", "", vUUID))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "r1") {
		t.Fatalf("list runs failed: %d %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	r := ctxReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/runs/"+vUUID, "", vCaller, vSlug, map[string]string{"id": vUUID, "run_id": vUUID})
	s.handleGetRun(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("get run HTTP %d: %s", rec.Code, rec.Body.String())
	}
	var out runDetail
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	if len(out.Cases) != 2 || out.Cases[0].CaseID != 1 {
		t.Errorf("terminal run must include sorted cases, got %+v", out.Cases)
	}
}

// ---- worker -----------------------------------------------------------------

func TestRunSilver_DeterministicCheckPasses(t *testing.T) {
	st := &fakeSilverStore{
		evals:   json.RawMessage(`{"evals":[{"id":1,"prompt":"say hi","checks":[{"type":"no_error"}]}]}`),
		evalsOK: true,
	}
	s := silverServer(st, &fakeEvalJobs{})
	s.llm = evalModel(t, func(evalModelCall) bool { return false })
	var loaded []string
	s.evalLoader = fakeEvalLoader{ok: true, versions: &loaded, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: "Be warm.", RuntimeMode: "sovereign",
		Frontmatter: json.RawMessage(`{"description":"greeter"}`),
		ContentHash: "h-v7", Evals: st.evals,
	}}

	err := s.runSilver(context.Background(), SilverEvalArgs{
		RunID: "run-9", SkillID: vUUID, CollectiveID: "c-uuid",
		CollectiveSlug: "c0", CallerID: vCaller, AppliedThreshold: 0.6, VersionID: "v7",
	})
	if err != nil {
		t.Fatalf("runSilver err: %v", err)
	}
	if len(st.completed) != 1 || st.completed[0].status != "passed" {
		t.Fatalf("expected a passed completion, got %+v", st.completed)
	}
	// It ran the frozen version and stamps that version's hash.
	if len(loaded) != 1 || loaded[0] != "v7" || st.completed[0].contentHash != "h-v7" {
		t.Errorf("loaded %v, completed hash %q; want version v7 and its hash", loaded, st.completed[0].contentHash)
	}
	if len(st.cases) != 1 || st.cases[0].WithPasses != 1 {
		t.Errorf("expected one graded case with a passing check, got %+v", st.cases)
	}
}

func TestRunSilver_GoldKindCallsFinishGoldRun(t *testing.T) {
	st := &fakeSilverStore{
		evals:   json.RawMessage(`{"evals":[{"id":1,"prompt":"say hi","checks":[{"type":"no_error"}]}]}`),
		evalsOK: true,
	}
	s := silverServer(st, &fakeEvalJobs{})
	s.llm = evalModel(t, func(evalModelCall) bool { return false })
	var loaded []string
	s.evalLoader = fakeEvalLoader{ok: true, versions: &loaded, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: "Be warm.", RuntimeMode: "sovereign",
		Frontmatter: json.RawMessage(`{"description":"greeter"}`), Evals: st.evals,
	}}
	gold := &fakeGoldStore{prevFound: false}
	s.gold = gold

	err := s.runSilver(context.Background(), SilverEvalArgs{
		RunID: "run-gold-1", SkillID: vUUID, CollectiveID: "c-uuid",
		CollectiveSlug: "c0", CallerID: vCaller, AppliedThreshold: 0.6,
		RunKind: "gold", TargetVendor: failTestVendor, TargetModel: failTestModel,
		GoldTargetID: "t1", GoldContentHash: "h1",
	})
	if err != nil {
		t.Fatalf("runSilver err: %v", err)
	}
	if len(gold.marked) != 1 || gold.marked[0] != "t1" {
		t.Errorf("expected finishGoldRun to mark target t1, got %v", gold.marked)
	}
	// Gold monitors what agents run: live, never a draft.
	if len(loaded) != 1 || loaded[0] != "" {
		t.Errorf("gold loaded versions %v, want live (\"\")", loaded)
	}
}

func TestRunSilver_SkillGoneMarksError(t *testing.T) {
	st := &fakeSilverStore{}
	s := silverServer(st, &fakeEvalJobs{})
	s.evalLoader = fakeEvalLoader{ok: false}
	if err := s.runSilver(context.Background(), SilverEvalArgs{RunID: "r"}); err != nil {
		t.Fatalf("unrecoverable load should swallow error, got %v", err)
	}
	if len(st.completed) != 1 || st.completed[0].status != "error" {
		t.Errorf("missing skill must mark run errored, got %+v", st.completed)
	}
}

// ---- S4 additions: preflight, improve-description, trigger-leg, jsonUnmarshal ----

func TestHandleSilverRun_PreflightFires(t *testing.T) {
	// Skill found with a generic description → preflight fires → 400 with preflight_hints.
	validDoc := json.RawMessage(`{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"no_error"}]}]}`)
	st := &fakeSilverStore{evals: validDoc, evalsOK: true, insertID: "run-1"}
	s := silverServer(st, &fakeEvalJobs{})
	s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: "Reply warmly.",
		Frontmatter: json.RawMessage(`{"description":"A helpful skill."}`),
	}}
	s.llm = keyedLLM
	rec := httptest.NewRecorder()
	s.handleSilverRun(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs/silver", "", vUUID))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 from preflight, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "preflight_hints") {
		t.Errorf("expected preflight_hints in 400, got: %s", rec.Body.String())
	}
	// bypass=1 skips preflight and enqueues normally
	rec2 := httptest.NewRecorder()
	r2 := ctxReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs/silver?bypass=1", "", vCaller, vSlug, map[string]string{"id": vUUID})
	s.handleSilverRun(rec2, withCode(s, r2, "tier=silver"))
	if rec2.Code != http.StatusAccepted {
		t.Fatalf("bypass should enqueue, got %d: %s", rec2.Code, rec2.Body.String())
	}
}

func TestHandleImproveDescription(t *testing.T) {
	t.Run("invalid skill id → 400", func(t *testing.T) {
		s := silverServer(&fakeSilverStore{}, &fakeEvalJobs{})
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/skills/not-a-uuid/description/improve", "", vCaller, vSlug, map[string]string{"id": "not-a-uuid"})
		s.handleImproveDescription(rec, r)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("HTTP %d, want 400: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("skill not found → 404", func(t *testing.T) {
		s := silverServer(&fakeSilverStore{}, &fakeEvalJobs{})
		s.evalLoader = fakeEvalLoader{ok: false}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/skills/"+vUUID+"/description/improve", "", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleImproveDescription(rec, r)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("HTTP %d, want 404: %s", rec.Code, rec.Body.String())
		}
	})
	t.Run("nopLLM returns no candidates → 502", func(t *testing.T) {
		s := silverServer(&fakeSilverStore{}, &fakeEvalJobs{})
		s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
			ID: vUUID, Name: "greeter", Body: "Reply warmly.",
			Frontmatter: json.RawMessage(`{"description":"Use this when greeted."}`),
		}}
		rec := httptest.NewRecorder()
		r := ctxReq(http.MethodPost, "/v1/skills/"+vUUID+"/description/improve", "", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleImproveDescription(rec, r)
		if rec.Code != http.StatusBadGateway {
			t.Fatalf("HTTP %d, want 502 (nopLLM yields no candidates): %s", rec.Code, rec.Body.String())
		}
	})
}

func TestDescriptionPreflight(t *testing.T) {
	sk := evalSkillData{
		Name:        "greet-skill",
		Frontmatter: json.RawMessage(`{"description":"A helpful skill."}`),
		Body:        "# Greeting\nWhen greeted, reply warmly.",
	}
	hints := descriptionPreflight(sk)
	if len(hints) == 0 {
		t.Error("generic description should produce at least one preflight hint")
	}
	// specific description with when-clause passes
	sk2 := evalSkillData{
		Name:        "greet-skill",
		Frontmatter: json.RawMessage(`{"description":"Use this skill when a user sends a greeting — replies warmly."}`),
		Body:        "# Greeting\nWhen greeted, reply warmly.",
	}
	if got := descriptionPreflight(sk2); len(got) != 0 {
		t.Errorf("specific description should pass preflight, got hints: %v", got)
	}
}

func TestRunTriggerLeg_EmptyDescription(t *testing.T) {
	st := &fakeSilverStore{}
	s := silverServer(st, &fakeEvalJobs{})
	sk := evalSkillData{
		ID: vUUID, Name: "greeter", Body: "Reply warmly.",
		Frontmatter: json.RawMessage(`{"description":""}`),
	}
	harness := registryAgent{Name: "t", OwnerPartner: vCaller, SystemPrompt: "s", ResponseField: "answer"}
	resolved := s.resolveLLM(context.Background(), harness, "c-uuid", vCaller, "")
	args := SilverEvalArgs{SkillID: vUUID, CollectiveID: "c-uuid", CallerID: vCaller}
	trig, _ := s.runTriggerLeg(context.Background(), args, sk, harness, resolved, nil)
	if trig == nil || trig.Passed {
		t.Errorf("empty description should return non-nil failed summary, got %+v", trig)
	}
}

func TestJsonUnmarshal(t *testing.T) {
	var out struct {
		X int `json:"x"`
	}
	// empty raw — covers the nil-safe branch
	if err := jsonUnmarshal(nil, &out); err != nil {
		t.Errorf("nil raw should return nil error, got %v", err)
	}
	if err := jsonUnmarshal([]byte{}, &out); err != nil {
		t.Errorf("empty raw should return nil error, got %v", err)
	}
	// valid JSON
	if err := jsonUnmarshal([]byte(`{"x":42}`), &out); err != nil || out.X != 42 {
		t.Errorf("valid JSON should parse correctly: err=%v out=%+v", err, out)
	}
}
