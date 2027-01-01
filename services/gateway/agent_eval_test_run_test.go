// A test run (ADR-0177 §4/§7): asked as the runner, marked inside the process,
// and never paying for a case twice.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/riverqueue/river/rivertype"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// closedAgent is one the live access rules refuse the runner, and whose owner
// approves every request.
func closedAgent() *registryAccessResponse {
	ar := allowedAccess("tell-me-a-joke")
	ar.Access = registryAccessDecision{Allowed: false, Reason: "no policy match"}
	ar.Agent.RequiresApproval = true
	return ar
}

func interactRequest(marked bool) *http.Request {
	r := ctxReq(http.MethodPost, "/v1/interactions?test=true",
		`{"agent_id":"`+vUUID+`","engagement_level":"assistant","test":true,"payload":{"query":"hi","test":true}}`,
		vCaller, vSlug, nil)
	for _, h := range []string{"X-Test", "X-Test-Run", "Test"} {
		r.Header.Set(h, "true")
	}
	if marked {
		r = r.WithContext(withTestRun(r.Context(), payerMember))
	}
	return r
}

func outboxPayloads(t *testing.T, ob *fakeOutboxStore, eventType string) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, e := range ob.events {
		if e.eventType != eventType {
			continue
		}
		var p map[string]any
		if err := json.Unmarshal(e.payload, &p); err != nil {
			t.Fatal(err)
		}
		out = append(out, p)
	}
	return out
}

func TestHandleInteract_TestMark(t *testing.T) {
	t.Run("no request can set it", func(t *testing.T) {
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: closedAgent()})
		rec := httptest.NewRecorder()
		srv.handleInteract(rec, interactRequest(false))
		if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "no policy match") {
			t.Fatalf("status = %d, body=%s, want the live refusal", rec.Code, rec.Body)
		}
		for _, p := range outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "interaction.denied") {
			if _, marked := p["test"]; marked {
				t.Fatalf("a request marked itself a test: %v", p)
			}
		}
	})

	t.Run("marked in process, an editor of a closed agent is answered and tagged", func(t *testing.T) {
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: closedAgent()})
		rec := httptest.NewRecorder()
		srv.handleInteract(rec, interactRequest(true))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"status":"ok"`) {
			t.Fatalf("status = %d, body=%s, want an answer with no approval step", rec.Code, rec.Body)
		}
		got := outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "interaction.executed")
		if len(got) != 1 || got[0]["test"] != true || got[0]["caller_partner"] != vCaller {
			t.Fatalf("interaction = %v, want one test of the runner's", got)
		}
	})

	t.Run("marked, someone who cannot edit is refused", func(t *testing.T) {
		srv, _ := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
		srv.agentEditors = &fakeAgentEditor{resp: allowedAccess("tell-me-a-joke"), refuse: true}
		rec := httptest.NewRecorder()
		srv.handleInteract(rec, interactRequest(true))
		if rec.Code != http.StatusForbidden || len(srv.outbox.(*fakeOutboxStore).events) != 0 {
			t.Fatalf("status = %d, want 403 and nothing emitted", rec.Code)
		}
	})
}

func TestTestRunSpendIsEvalSpend(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: discardLogger(), outbox: ob}
	usage := &LLMResponse{Vendor: "anthropic", Model: "m", RoutedSkillID: "skill", CounterfactualVendor: "anthropic"}
	s.emitLLMUsage(withTestRun(context.Background(), payerMember), "c", "i", registryAgent{ID: vUUID}, vCaller, "2026-01-01T00:00:00Z", usage)
	got := outboxPayloads(t, ob, "llm.usage")
	if len(got) != 1 || got[0]["source"] != "eval" || got[0]["eval_kind"] != "agent" {
		t.Fatalf("usage = %v, want eval spend of an agent", got)
	}
	if _, routed := got[0]["routed_skill_id"]; routed {
		t.Fatalf("a test is no part of the routing statistics: %v", got[0])
	}
}

func twoCaseArgs(t *testing.T) AgentEvalArgs {
	t.Helper()
	args := jokeRunArgs(t)
	args.CallerUsername = "dana"
	return args
}

// An attempt that stops after some cases leaves them; the next one asks only the
// rest.
func TestRunAgentEval_RetryKeepsFinishedCases(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	ob := srv.outbox.(*fakeOutboxStore)
	args := twoCaseArgs(t)
	store.cases = map[int]agentEvalCaseRow{1: {CaseID: 1, Prompt: "tell me a joke", Output: "kept", Passes: 1, Total: 1}}
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if n := len(outboxPayloads(t, ob, "interaction.executed")); n != 1 {
		t.Fatalf("asked %d cases, want only the unfinished one", n)
	}
	if store.cases[1].Output != "kept" || store.completed[0] != "run-1:passed" {
		t.Fatalf("cases = %+v, completed = %v", store.cases, store.completed)
	}
}

// An answer that was recorded and not yet graded is graded, not asked again.
func TestRunAgentEval_RetryGradesARecordedAnswer(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	raw, _ := json.Marshal(evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: "p", Assertions: []string{"is funny"}}}})
	args := twoCaseArgs(t)
	args.EvalsJSON = raw
	store.cases = map[int]agentEvalCaseRow{1: {CaseID: 1, Prompt: "p", Output: "kept",
		Results: caseResults{CheckResults: []evals.CheckResult{{Type: "no_error", Passed: true}}}}}
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if n := len(outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "interaction.executed")); n != 0 {
		t.Fatalf("asked %d cases, want none", n)
	}
	got := store.cases[1]
	if got.Output != "kept" || got.Total != 2 || got.Passes != 1 {
		t.Fatalf("case = %+v, want the kept answer graded", got)
	}
}

// A case that cannot be recorded stops the attempt: going on would pay for
// answers the next attempt cannot see.
func TestRunAgentEval_UnrecordedCaseStopsTheAttempt(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	store.insertErr = errors.New("db down")
	if err := srv.runAgentEval(context.Background(), twoCaseArgs(t)); err == nil {
		t.Fatal("want an error so River retries")
	}
	if n := len(outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "interaction.executed")); n != 1 || len(store.completed) != 0 {
		t.Fatalf("asked %d cases, completed %v; want one and none", n, store.completed)
	}
}

func TestRunAgentEval_FinishedRunIsNotRunAgain(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	store.status = "failed"
	if err := srv.runAgentEval(context.Background(), twoCaseArgs(t)); err != nil {
		t.Fatal(err)
	}
	if len(srv.outbox.(*fakeOutboxStore).events) != 0 || len(store.completed) != 0 {
		t.Fatalf("a finished run was run again: %v", store.completed)
	}
}

func TestRunAgentEval_SkillsChangedBetweenAttempts(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	srv.skillRuntime = &republishingSkillStore{}
	srv.keyStore = staticKeyStore{key: make([]byte, 32)}
	store.cases = map[int]agentEvalCaseRow{1: {CaseID: 1, Passes: 1, Total: 1}}
	store.versions = []agentEvalSkillVersion{{SkillID: "skill-1", VersionID: "older"}}
	if err := srv.runAgentEval(context.Background(), twoCaseArgs(t)); err != nil {
		t.Fatal(err)
	}
	if store.failReason != reasonRunSkillsMoved || len(srv.outbox.(*fakeOutboxStore).events) != 0 {
		t.Fatalf("reason = %q, completed = %v", store.failReason, store.completed)
	}
}

func TestAgentEvalArgs_AtMostThreeAttempts(t *testing.T) {
	if got := (AgentEvalArgs{}).InsertOpts().MaxAttempts; got != 3 {
		t.Fatalf("MaxAttempts = %d, want 3", got)
	}
}

func TestCaseReason(t *testing.T) {
	for name, tc := range map[string]struct {
		c    agentCaseDetail
		want string
	}{
		"passed":     {agentCaseDetail{Passes: 1, Total: 1}, ""},
		"skipped":    {agentCaseDetail{Skipped: true}, ""},
		"not asked":  {agentCaseDetail{Total: 1, ReachabilityError: "error: no model"}, "error: no model"},
		"not graded": {agentCaseDetail{}, "not graded"},
		"both failed": {agentCaseDetail{Total: 2, Results: caseResults{
			CheckResults:     []evals.CheckResult{{Type: "contains", Claim: "soil"}},
			AssertionResults: []evals.AssertionResult{{Text: "asks first", Evidence: "it did not"}},
		}}, "check failed: contains soil; assertion not met: asks first (it did not)"},
	} {
		if got := caseReason(tc.c); got != tc.want {
			t.Errorf("%s: reason = %q, want %q", name, got, tc.want)
		}
	}
}

// countingLLM serves every model call from handler and counts them.
func countingLLM(t *testing.T, calls *int, handler http.HandlerFunc) *LLMClient {
	t.Helper()
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls++
		handler(w, r)
	}))
	t.Cleanup(ts.Close)
	return &LLMClient{APIKey: "test-key", Endpoint: ts.URL, HTTP: ts.Client()}
}

// A case an earlier attempt graded is not judged again.
func TestRunAgentEval_RetryDoesNotJudgeAGradedCaseAgain(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	var calls int
	srv.llm = countingLLM(t, &calls, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	})
	raw, _ := json.Marshal(evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: "p", Assertions: []string{"is funny"}}}})
	args := twoCaseArgs(t)
	args.EvalsJSON = raw
	store.cases = map[int]agentEvalCaseRow{1: {CaseID: 1, Prompt: "p", Output: "kept", Passes: 1, Total: 1}}
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	if calls != 0 || len(outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "llm.usage")) != 0 {
		t.Fatalf("made %d model calls, want none", calls)
	}
	if got := store.cases[1]; got.Passes != 1 || got.Total != 1 {
		t.Fatalf("case = %+v, want the earlier grade", got)
	}
}

// A job stopped while the agent is answering keeps nothing for that case, so the
// next attempt asks it.
func TestRunAgentEval_StoppedDuringAnAnswerKeepsNoCase(t *testing.T) {
	resp := allowedAccess("gardening-guidance")
	resp.Agent.SystemPrompt = "You advise on gardens."
	srv, store := workerTestServer(t, fakeAccessResolver{resp: resp})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	var calls int
	srv.llm = countingLLM(t, &calls, func(w http.ResponseWriter, _ *http.Request) {
		stop()
		w.WriteHeader(http.StatusInternalServerError)
	})
	args := twoCaseArgs(t)
	args.AgentName = "gardening-guidance"
	if err := srv.runAgentEval(ctx, args); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want the cancellation so River tries again", err)
	}
	if calls == 0 || len(store.cases) != 0 || len(store.completed) != 0 {
		t.Fatalf("calls = %d, cases = %+v, completed = %v; want nothing kept", calls, store.cases, store.completed)
	}
}

// stopOnAnswer stops the job as soon as an answer is in, and then refuses any
// write made on the stopped context, as a database would.
type stopOnAnswer struct {
	*fakeAgentEvalStore
	ob   *fakeOutboxStore
	stop context.CancelFunc
}

func (s stopOnAnswer) InsertOutbox(ctx context.Context, id, collectiveID, eventType string, payload []byte) error {
	if eventType == "interaction.executed" {
		s.stop()
	}
	return s.ob.InsertOutbox(ctx, id, collectiveID, eventType, payload)
}

func (s stopOnAnswer) InsertAgentEvalCase(ctx context.Context, runID string, c agentEvalCaseRow) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return s.fakeAgentEvalStore.InsertAgentEvalCase(ctx, runID, c)
}

// An answer that is paid for is kept even when the job is being stopped.
func TestRunAgentEval_StoppedAfterAnAnswerKeepsIt(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: allowedAccess("tell-me-a-joke")})
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	hook := stopOnAnswer{fakeAgentEvalStore: store, ob: srv.outbox.(*fakeOutboxStore), stop: stop}
	srv.outbox, srv.agentEvals = hook, hook
	raw, _ := json.Marshal(oneCaseDoc())
	args := twoCaseArgs(t)
	args.EvalsJSON = raw
	if err := srv.runAgentEval(ctx, args); err != nil {
		t.Fatal(err)
	}
	if ctx.Err() == nil || store.cases[1].Output == "" {
		t.Fatalf("cases = %+v, want the answer kept by a stopped job", store.cases)
	}
}

// After the last attempt the run says why it gave up.
func TestAgentEvalErrorHandler_LastAttemptStoresAReason(t *testing.T) {
	encoded, _ := json.Marshal(AgentEvalArgs{RunID: "run-1"})
	job := func(attempt int) *rivertype.JobRow {
		return &rivertype.JobRow{Kind: (AgentEvalArgs{}).Kind(), Attempt: attempt, MaxAttempts: 3, EncodedArgs: encoded}
	}
	for name, give := range map[string]func(agentEvalErrorHandler, *rivertype.JobRow){
		"error": func(h agentEvalErrorHandler, j *rivertype.JobRow) {
			h.HandleError(context.Background(), j, errors.New("db down"))
		},
		"panic": func(h agentEvalErrorHandler, j *rivertype.JobRow) {
			h.HandlePanic(context.Background(), j, "boom", "")
		},
	} {
		t.Run(name, func(t *testing.T) {
			store := &fakeAgentEvalStore{}
			h := agentEvalErrorHandler{srv: &server{agentEvals: store, logger: discardLogger()}}
			give(h, job(2))
			if len(store.completed) != 0 {
				t.Fatalf("completed = %v before the last attempt", store.completed)
			}
			give(h, job(3))
			if store.failReason != reasonRunAttempts || reasonRunAttempts == "" {
				t.Fatalf("reason = %q, want %q", store.failReason, reasonRunAttempts)
			}
		})
	}
}
