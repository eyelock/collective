package main

import (
	"context"
	"encoding/json"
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
	home string
}

func (f fakeAgentEvalFixtures) Load(name string) (evals.EvalsDoc, string, bool) {
	d, ok := f.docs[name]
	return d, f.home, ok
}

func oneCaseDoc() evals.EvalsDoc {
	return evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: "hi", Checks: []evals.EvalCheck{{Type: "no_error"}}}}}
}

// --- submit handler ------------------------------------------------------------

type fakeAgentEvalStore struct {
	evalMemberID  string
	memberFound   bool
	completed     []string
	skillVersions []agentEvalSkillVersion
	runAgentID    string // the agent the one stored run belongs to
}

func (f *fakeAgentEvalStore) InsertAgentEvalRun(context.Context, agentEvalRunRow) (string, error) {
	return "run-1", nil
}
func (f *fakeAgentEvalStore) UpdateAgentEvalStatus(context.Context, string, string) error { return nil }
func (f *fakeAgentEvalStore) CompleteAgentEvalRun(_ context.Context, runID, status, _, _, _ string, _ bool, _ json.RawMessage) error {
	f.completed = append(f.completed, runID+":"+status)
	return nil
}
func (f *fakeAgentEvalStore) InsertAgentEvalCase(context.Context, string, agentEvalCaseRow) error {
	return nil
}
func (f *fakeAgentEvalStore) ListAgentEvalRuns(context.Context, string, string) ([]agentRunListItem, error) {
	return nil, nil
}
func (f *fakeAgentEvalStore) GetAgentEvalRun(_ context.Context, runID, agentID, _ string) (agentRunDetail, bool, error) {
	if agentID != f.runAgentID {
		return agentRunDetail{}, false, nil
	}
	return agentRunDetail{RunID: runID, Status: "queued"}, true, nil
}
func (f *fakeAgentEvalStore) GetAgentEvalRunCases(context.Context, string) ([]agentCaseDetail, error) {
	return nil, nil
}
func (f *fakeAgentEvalStore) EvalMemberID(context.Context, string) (string, bool, error) {
	return f.evalMemberID, f.memberFound, nil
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

func submitServer(reg accessResolver, store *fakeAgentEvalStore, jobs *fakeAgentEvalJobs, fixtures agentEvalFixtureLoader) *server {
	return &server{
		logger:            discardLogger(),
		collectives:       happyResolver(),
		registry:          reg,
		agentEvals:        store,
		agentEvalJobs:     jobs,
		agentEvalFixtures: fixtures,
	}
}

func TestHandleSubmitAgentEvalRun(t *testing.T) {
	fixtures := fakeAgentEvalFixtures{docs: map[string]evals.EvalsDoc{"pick-me-some-music": oneCaseDoc()}, home: "in-repo"}

	t.Run("happy path enqueues a job", func(t *testing.T) {
		store := &fakeAgentEvalStore{evalMemberID: "member-1", memberFound: true}
		jobs := &fakeAgentEvalJobs{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, jobs, fixtures)
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleSubmitAgentEvalRun(rec, req)
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
		}
		if len(jobs.enqueued) != 1 {
			t.Fatalf("expected 1 enqueued job, got %d", len(jobs.enqueued))
		}
		if jobs.enqueued[0].EvalMemberID != "member-1" {
			t.Fatalf("eval member id not threaded through: %+v", jobs.enqueued[0])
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
				store := &fakeAgentEvalStore{evalMemberID: "member-1", memberFound: true}
				jobs := &fakeAgentEvalJobs{}
				access := allowedAccess("pick-me-some-music")
				access.Agent.RuntimeURL = tc.runtimeURL
				s := submitServer(fakeAccessResolver{resp: access}, store, jobs, fixtures)
				rec := httptest.NewRecorder()
				req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
				s.handleSubmitAgentEvalRun(rec, req)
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

	t.Run("no fixture for this agent -> 400", func(t *testing.T) {
		store := &fakeAgentEvalStore{evalMemberID: "member-1", memberFound: true}
		jobs := &fakeAgentEvalJobs{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("no-such-fixture")}, store, jobs, fixtures)
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleSubmitAgentEvalRun(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})

	t.Run("no eval-runner member provisioned -> 400", func(t *testing.T) {
		store := &fakeAgentEvalStore{memberFound: false}
		jobs := &fakeAgentEvalJobs{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, jobs, fixtures)
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleSubmitAgentEvalRun(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if len(jobs.enqueued) != 0 {
			t.Fatalf("should not have enqueued a job")
		}
	})

	t.Run("submitter denied access to the agent -> 403", func(t *testing.T) {
		store := &fakeAgentEvalStore{evalMemberID: "member-1", memberFound: true}
		jobs := &fakeAgentEvalJobs{}
		denied := &registryAccessResponse{
			Agent:  registryAgent{ID: vUUID, Name: "pick-me-some-music"},
			Access: registryAccessDecision{Allowed: false, Reason: "no policy match"},
		}
		s := submitServer(fakeAccessResolver{resp: denied}, store, jobs, fixtures)
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleSubmitAgentEvalRun(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", rec.Code)
		}
	})
}

// --- list/get handlers: ResolveAccess gate (bug: these leaked full eval ------
// transcripts to any tenant member regardless of ACL) --------------------------

// deniedAgentAccess builds a deny decision, matching the submit handler's own
// "submitter denied access" fixture shape.
func deniedAgentAccess() *registryAccessResponse {
	return &registryAccessResponse{
		Agent:  registryAgent{ID: vUUID, Name: "pick-me-some-music"},
		Access: registryAccessDecision{Allowed: false, Reason: "no policy match"},
	}
}

func TestHandleListAgentEvalRuns_ACLGate(t *testing.T) {
	t.Run("member with no access to the agent is denied", func(t *testing.T) {
		store := &fakeAgentEvalStore{}
		s := submitServer(fakeAccessResolver{resp: deniedAgentAccess()}, store, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs", "", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleListAgentEvalRuns(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("member with access is allowed through to the store", func(t *testing.T) {
		store := &fakeAgentEvalStore{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs", "", vCaller, vSlug, map[string]string{"id": vUUID})
		s.handleListAgentEvalRuns(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200, body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleGetAgentEvalRun_ACLGate(t *testing.T) {
	t.Run("member with no access to the agent is denied", func(t *testing.T) {
		store := &fakeAgentEvalStore{}
		s := submitServer(fakeAccessResolver{resp: deniedAgentAccess()}, store, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs/"+vUUID, "", vCaller, vSlug,
			map[string]string{"id": vUUID, "run_id": vUUID})
		s.handleGetAgentEvalRun(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("status = %d, want 403, body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("member with access is allowed through to the store", func(t *testing.T) {
		store := &fakeAgentEvalStore{}
		s := submitServer(fakeAccessResolver{resp: allowedAccess("pick-me-some-music")}, store, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})
		rec := httptest.NewRecorder()
		req := ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs/"+vUUID, "", vCaller, vSlug,
			map[string]string{"id": vUUID, "run_id": vUUID})
		s.handleGetAgentEvalRun(rec, req)
		// Not found (fakeAgentEvalStore.GetAgentEvalRun returns ok=false), but
		// crucially it got PAST the ACL gate to reach the store at all.
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 (past the ACL gate, run just doesn't exist), body=%s", rec.Code, rec.Body.String())
		}
	})
}

func TestHandleAgentEvalRunReads_SameAccessLevelAsSubmit(t *testing.T) {
	bounded := allowedAccess("pick-me-some-music")
	bounded.Access.Level = accessLevelBounded
	s := submitServer(fakeAccessResolver{resp: bounded}, &fakeAgentEvalStore{runAgentID: vUUID}, &fakeAgentEvalJobs{}, fakeAgentEvalFixtures{})

	for name, tc := range map[string]struct {
		handler http.HandlerFunc
		paths   map[string]string
	}{
		"list": {s.handleListAgentEvalRuns, map[string]string{"id": vUUID}},
		"get":  {s.handleGetAgentEvalRun, map[string]string{"id": vUUID, "run_id": vUUID}},
	} {
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.handler(rec, ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs", "", vCaller, vSlug, tc.paths))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), reasonBoundedOnly) {
				t.Fatalf("status = %d, want 403 %q, body=%s", rec.Code, reasonBoundedOnly, rec.Body.String())
			}
		})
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
