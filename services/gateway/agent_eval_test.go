package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// --- pure functions ----------------------------------------------------------

func TestAgentContentHash_OrderIndependent(t *testing.T) {
	a := agentContentHash("prompt", []string{"h1", "h2"})
	b := agentContentHash("prompt", []string{"h2", "h1"})
	if a != b {
		t.Fatalf("hash should be order-independent: %s != %s", a, b)
	}
	c := agentContentHash("different prompt", []string{"h1", "h2"})
	if a == c {
		t.Fatalf("hash should change when the system prompt changes")
	}
}

func TestRunAgentChecks_SafeguardsPresent(t *testing.T) {
	checks := []evals.EvalCheck{{Type: "safeguards_present"}, {Type: "no_error"}}

	present := runAgentChecks(checks, "a fine answer", true)
	if len(present) != 2 {
		t.Fatalf("want 2 results, got %d", len(present))
	}
	for _, r := range present {
		if !r.Passed {
			t.Errorf("check %s: want passed, got failed: %s", r.Type, r.Evidence)
		}
	}

	absent := runAgentChecks(checks, "a fine answer", false)
	var sawFailure bool
	for _, r := range absent {
		if r.Type == "safeguards_present" {
			if r.Passed {
				t.Errorf("safeguards_present should fail when no envelope was returned")
			}
			sawFailure = true
		}
	}
	if !sawFailure {
		t.Fatalf("expected a safeguards_present result")
	}
}

func TestParseSingleJudge(t *testing.T) {
	reply := `Sure, here it is: {"verdicts":[{"index":0,"passed":true,"evidence":"it did the thing"}]} thanks`
	verdicts, ok := parseSingleJudge(reply)
	if !ok {
		t.Fatalf("expected ok=true")
	}
	if len(verdicts) != 1 || !verdicts[0].Passed {
		t.Fatalf("unexpected verdicts: %+v", verdicts)
	}

	if _, ok := parseSingleJudge("no json here"); ok {
		t.Fatalf("expected ok=false for unparseable reply")
	}
}

func TestAggregateAgentBenchmark(t *testing.T) {
	rows := []agentEvalCaseRow{
		{Passes: 2, Total: 3},
		{Passes: 1, Total: 1},
		{Skipped: true, Passes: 99, Total: 99}, // must be excluded
	}
	b := aggregateAgentBenchmark(rows, 1)
	if b.CasesRun != 2 || b.Passes != 3 || b.Total != 4 || b.ReachabilityFailures != 1 {
		t.Fatalf("unexpected benchmark: %+v", b)
	}
}

// --- fixture loader ------------------------------------------------------------

type fakeAgentEvalFixtures struct {
	docs map[string]evals.EvalsDoc
}

func (f fakeAgentEvalFixtures) Load(name string) (evals.EvalsDoc, bool) {
	d, ok := f.docs[name]
	return d, ok
}

func oneCaseDoc() evals.EvalsDoc {
	return evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: "hi", Checks: []evals.EvalCheck{{Type: "no_error"}}}}}
}

// --- submit handler ------------------------------------------------------------

type fakeAgentEvalStore struct {
	completed     []string
	failReason    string
	status        string
	versions      []agentEvalSkillVersion
	cases         map[int]agentEvalCaseRow
	insertErr     error
	skillVersions []agentEvalSkillVersion
	runAgentID    string // the agent the one stored run belongs to
	inserted      []agentEvalRunRow
	suite         json.RawMessage
	revision      int

	calls, failed int
	last          lastAgentRun
	usage         map[string]agentRunUsage
	listed        []agentRunListItem
	costErr       error

	tested         *agentEvalTested // the stored copy
	partnerRuntime bool
	rewritten      int // times the worker corrected it
	testedErr      error
}

func (f *fakeAgentEvalStore) SetAgentEvalTested(_ context.Context, _ string, t agentEvalTested, runtime bool) error {
	f.tested, f.rewritten, f.partnerRuntime = &t, f.rewritten+1, runtime
	if runtime {
		f.versions, f.skillVersions = nil, nil
	}
	return f.testedErr
}

func (f *fakeAgentEvalStore) AddAgentEvalRunCalls(_ context.Context, _ string, calls, failed int) error {
	f.calls, f.failed = f.calls+calls, f.failed+failed
	return f.costErr
}
func (f *fakeAgentEvalStore) LastAgentEvalRun(context.Context, string, string) (lastAgentRun, error) {
	return f.last, f.costErr
}
func (f *fakeAgentEvalStore) AgentEvalRunUsage(context.Context, string, []string) (map[string]agentRunUsage, error) {
	return f.usage, f.costErr
}

func (f *fakeAgentEvalStore) GetAgentEvalSuite(context.Context, string, string) (agentEvalSuite, bool, error) {
	return agentEvalSuite{Evals: f.suite, Revision: f.revision}, f.revision > 0, nil
}
func (f *fakeAgentEvalStore) SaveAgentEvalSuite(_ context.Context, _, _ string, doc json.RawMessage, from int) (int, bool, error) {
	if from != f.revision {
		return 0, false, nil
	}
	f.suite, f.revision = doc, f.revision+1
	return f.revision, true, nil
}

// storedStore is a fakeAgentEvalStore that holds a saved suite.
func storedStore() *fakeAgentEvalStore {
	raw, _ := json.Marshal(oneCaseDoc())
	return &fakeAgentEvalStore{suite: raw, revision: 1}
}

// fakeAgentEditor answers the editor question with resp, saying the caller can
// edit the agent unless refuse is set. It records who was asked about.
type fakeAgentEditor struct {
	resp    *registryAccessResponse
	err     error
	refuse  bool
	callers []string
}

func (f *fakeAgentEditor) ResolveEditor(_ context.Context, _, _, callerID string) (*registryAccessResponse, error) {
	f.callers = append(f.callers, callerID)
	if f.err != nil {
		return nil, f.err
	}
	resp := *f.resp
	resp.Manages = !f.refuse
	return &resp, nil
}

func (f *fakeAgentEvalStore) InsertAgentEvalRun(_ context.Context, row agentEvalRunRow) (string, error) {
	f.inserted = append(f.inserted, row)
	return "run-1", nil
}
func (f *fakeAgentEvalStore) UpdateAgentEvalStatus(context.Context, string, string) error { return nil }
func (f *fakeAgentEvalStore) CompleteAgentEvalRun(_ context.Context, runID, status, _, _, _ string, _ bool, _ json.RawMessage) error {
	f.completed = append(f.completed, runID+":"+status)
	return nil
}
func (f *fakeAgentEvalStore) InsertAgentEvalCase(_ context.Context, _ string, c agentEvalCaseRow) error {
	if f.insertErr != nil {
		return f.insertErr
	}
	if f.cases == nil {
		f.cases = map[int]agentEvalCaseRow{}
	}
	f.cases[c.CaseID] = c
	return nil
}
func (f *fakeAgentEvalStore) FailAgentEvalRun(_ context.Context, runID, reason, _ string) error {
	f.completed = append(f.completed, runID+":error")
	f.failReason = reason
	return nil
}
func (f *fakeAgentEvalStore) ListAgentEvalRuns(context.Context, string, string) ([]agentRunListItem, error) {
	return f.listed, nil
}
func (f *fakeAgentEvalStore) GetAgentEvalRun(_ context.Context, runID, agentID, _ string) (agentRunDetail, bool, error) {
	// The worker reads with no run owner set, so an unset one matches any agent.
	if f.runAgentID != "" && agentID != f.runAgentID {
		return agentRunDetail{}, false, nil
	}
	status := "queued"
	if f.status != "" {
		status = f.status
	}
	src := runSource{tested: f.tested, partnerRuntime: f.partnerRuntime, runBy: vCaller}
	return agentRunDetail{RunID: runID, Status: status, SkillVersions: f.versions, runSource: src}, true, nil
}
func (f *fakeAgentEvalStore) GetAgentEvalRunCases(context.Context, string) ([]agentCaseDetail, error) {
	var out []agentCaseDetail
	for _, c := range f.cases {
		out = append(out, agentCaseDetail{CaseID: c.CaseID, Prompt: c.Prompt, Output: c.Output, Results: c.Results,
			Passes: c.Passes, Total: c.Total, Skipped: c.Skipped, ReachabilityError: c.ReachabilityError})
	}
	return out, nil
}
func (f *fakeAgentEvalStore) AgentSkillContentHashes(context.Context, string, string) ([]string, error) {
	return nil, nil
}

type fakeAgentEvalJobs struct {
	enqueued []AgentEvalArgs
	err      error
}

func (f *fakeAgentEvalJobs) enqueueAgentEval(_ context.Context, args AgentEvalArgs) error {
	if f.err != nil {
		return f.err
	}
	f.enqueued = append(f.enqueued, args)
	return nil
}

// submitServer lets the caller edit the agent reg describes.
func submitServer(reg fakeAccessResolver, store *fakeAgentEvalStore, jobs *fakeAgentEvalJobs, fixtures agentEvalFixtureLoader) *server {
	return &server{
		logger:            discardLogger(),
		llm:               keyedLLM, // a platform key, so a submit is not refused for want of one
		collectives:       happyResolver(),
		registry:          reg,
		agentEditors:      &fakeAgentEditor{resp: reg.resp, err: reg.err},
		agentEvals:        store,
		agentEvalJobs:     jobs,
		agentEvalFixtures: fixtures,
	}
}

func TestHandleSubmitAgentEvalRun(t *testing.T) {
	fixtures := fakeAgentEvalFixtures{docs: map[string]evals.EvalsDoc{"pick-me-some-music": oneCaseDoc()}}

	t.Run("happy path enqueues a job", func(t *testing.T) {
		store := storedStore()
		jobs := &fakeAgentEvalJobs{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, jobs, fixtures)
		rec := submitEstimated(t, s)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		if len(jobs.enqueued) != 1 {
			t.Fatalf("expected 1 enqueued job, got %d", len(jobs.enqueued))
		}
		if jobs.enqueued[0].CallerID != vCaller || jobs.enqueued[0].CallerUsername != "test-user" {
			t.Fatalf("runner not threaded through: %+v", jobs.enqueued[0])
		}
	})

	t.Run("job says whether the agent runs on its Partner's runtime", func(t *testing.T) {
		for _, tc := range []struct {
			name, runtimeURL string
			want             bool
		}{
			{"with a RuntimeURL", "https://runtime.example.test/invoke", true},
			{"without a RuntimeURL", "", false},
		} {
			t.Run(tc.name, func(t *testing.T) {
				store := storedStore()
				jobs := &fakeAgentEvalJobs{}
				access := allowedAccess("pick-me-some-music")
				access.Agent.RuntimeURL = tc.runtimeURL
				s := submitServer(fakeAccessResolver{resp: access}, store, jobs, fixtures)
				rec := submitEstimated(t, s)
				if rec.Code != http.StatusAccepted {
					t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
				}
				if len(jobs.enqueued) != 1 {
					t.Fatalf("expected 1 enqueued job, got %d", len(jobs.enqueued))
				}
				if got := jobs.enqueued[0].PartnerRuntime; got != tc.want {
					t.Fatalf("PartnerRuntime = %v, want %v", got, tc.want)
				}
			})
		}
	})

	t.Run("no suite saved -> 400, even with a shipped one", func(t *testing.T) {
		store := &fakeAgentEvalStore{}
		jobs := &fakeAgentEvalJobs{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, jobs, fixtures)
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleSubmitAgentEvalRun(rec, req)
		if rec.Code != http.StatusBadRequest || len(jobs.enqueued) != 0 {
			t.Fatalf("status = %d, enqueued %d, want 400 and none", rec.Code, len(jobs.enqueued))
		}
	})
}

// --- the editor gate (ADR-0177 §7) -------------------------------------------

func TestAgentEvalRoutes_OnlyEditors(t *testing.T) {
	// The caller may ask the agent, and cannot edit it.
	s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, storedStore(), &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
	editor := &fakeAgentEditor{resp: allowedAccess("pick-me-some-music"), refuse: true}
	s.agentEditors = editor
	ids := map[string]string{"id": vUUID, "run_id": vUUID}
	for name, h := range map[string]http.HandlerFunc{
		"get suite": s.handleGetAgentEvals,
		"put suite": s.handlePutAgentEvals,
		"submit":    s.handleSubmitAgentEvalRun,
		"list runs": s.handleListAgentEvalRuns,
		"get run":   s.handleGetAgentEvalRun,
	} {
		t.Run(name, func(t *testing.T) {
			editor.callers = nil
			rec := httptest.NewRecorder()
			h(rec, ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals", "{}", vCaller, vSlug, ids))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), reasonNotAgentEditor) {
				t.Fatalf("status = %d, body=%s, want 403 %q", rec.Code, rec.Body.String(), reasonNotAgentEditor)
			}
			if len(editor.callers) != 1 || editor.callers[0] != vCaller {
				t.Fatalf("asked about %v, want the caller", editor.callers)
			}
		})
	}
}

func TestAgentEvalRoutes_GateFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		err  error
		want int
	}{
		"no such agent":    {errAgentNotFound, http.StatusNotFound},
		"registry is down": {errors.New("boom"), http.StatusBadGateway},
	} {
		t.Run(name, func(t *testing.T) {
			s := submitServer(fakeAccessResolver{err: tc.err}, storedStore(), &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
			rec := httptest.NewRecorder()
			s.handleGetAgentEvals(rec, ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals", "", vCaller, vSlug, map[string]string{"id": vUUID}))
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
		})
	}
}

// An editor whom the live access rules refuse still reads the runs.
func TestAgentEvalRoutes_EditorNeedNotBeAbleToAsk(t *testing.T) {
	denied := &registryAccessResponse{
		Agent:  registryAgent{ID: vUUID, Name: "pick-me-some-music"},
		Access: registryAccessDecision{Allowed: false, Reason: "no policy match"},
	}
	s := submitServer(fakeAccessResolver{resp: denied}, storedStore(), &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
	rec := httptest.NewRecorder()
	s.handleListAgentEvalRuns(rec, ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs", "", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
	}
}

func TestHandleGetAgentEvalRun_ReadThroughOwningAgent(t *testing.T) {
	const otherAgent = "20000000-0000-0000-0000-000000000002"
	s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")},
		&fakeAgentEvalStore{runAgentID: vUUID}, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})

	for name, tc := range map[string]struct {
		agentID string
		want    int
	}{
		"its own agent": {vUUID, http.StatusOK},
		"another agent": {otherAgent, http.StatusNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			s.handleGetAgentEvalRun(rec, ctxReq(http.MethodGet, "/v1/agents/"+tc.agentID+"/evals/runs/"+vUUID, "", vCaller, vSlug,
				map[string]string{"id": tc.agentID, "run_id": vUUID}))
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d, body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}
}
