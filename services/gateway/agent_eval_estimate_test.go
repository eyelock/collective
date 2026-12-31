package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
)

func getAgentEstimate(t *testing.T, s *server, query string) (*httptest.ResponseRecorder, agentEvalEstimate) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleAgentEvalEstimate(rec, ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/estimate"+query, "", vCaller, vSlug, map[string]string{"id": vUUID}))
	var est agentEvalEstimate
	_ = json.Unmarshal(rec.Body.Bytes(), &est)
	return rec, est
}

func submitAgentRun(s *server, body string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	s.handleSubmitAgentEvalRun(rec, ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", body, vCaller, vSlug, map[string]string{"id": vUUID}))
	return rec
}

// submitEstimated starts a run with the code of its estimate, or with a stale
// one when there is no estimate to take it from.
func submitEstimated(t *testing.T, s *server) *httptest.ResponseRecorder {
	t.Helper()
	_, est := getAgentEstimate(t, s, "")
	code := est.Code
	if code == "" {
		code = "stale"
	}
	return submitAgentRun(s, `{"estimate_code":"`+code+`"}`)
}

// pricedServer estimates for a saved suite of one judged case, at a dollar a
// thousand tokens in and out.
func pricedServer(t *testing.T) (*server, *fakeAgentEvalStore, *fakeAgentEvalJobs, *fakeEvalCosts) {
	t.Helper()
	store := &fakeAgentEvalStore{suite: judgedSuite(t), revision: 1}
	jobs := &fakeAgentEvalJobs{}
	s := submitServer(fakeAccessResolver{resp: othersAgent()}, store, jobs, fakeAgentEvalFixtures{})
	costs := &fakeEvalCosts{price: evalPrice{Input: 1000, Output: 1000}}
	s.evalCosts = costs
	return s, store, jobs, costs
}

func TestAgentEvalEstimate(t *testing.T) {
	t.Run("answers and grading, from the length", func(t *testing.T) {
		s, _, _, _ := pricedServer(t)
		rec, est := getAgentEstimate(t, s, "")
		if rec.Code != http.StatusOK || est.PriceStatus != costEstimated || est.Basis != basisLength || est.Cases != 1 {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
		}
		if est.Answers.Model == nil || est.Grading == nil || est.Grading.Model == nil ||
			est.Answers.KeySource == "" || est.Payer != payerMember || est.Code == "" {
			t.Fatalf("estimate = %s, want both models and who pays", rec.Body)
		}
		// Each call's output is the full allowance.
		if *est.Answers.AmountUSD < defaultMaxTokens/1000 || *est.AmountUSD != *est.Answers.AmountUSD+*est.Grading.AmountUSD {
			t.Fatalf("amounts = %s", rec.Body)
		}
	})

	t.Run("no assertions, no grading", func(t *testing.T) {
		s, store, _, _ := pricedServer(t)
		store.suite, _ = json.Marshal(oneCaseDoc())
		_, est := getAgentEstimate(t, s, "")
		if est.Grading != nil || est.AmountUSD == nil || *est.AmountUSD != *est.Answers.AmountUSD {
			t.Fatalf("estimate = %+v", est)
		}
	})

	t.Run("a model with no price is never $0", func(t *testing.T) {
		s, _, _, costs := pricedServer(t)
		costs.unpriced = true
		_, est := getAgentEstimate(t, s, "")
		if est.PriceStatus != costNoPriceSet || est.AmountUSD != nil || est.Answers.AmountUSD != nil || est.Grading.AmountUSD != nil {
			t.Fatalf("estimate = %+v", est)
		}
	})

	t.Run("a Partner's runtime: answers not known, grading given", func(t *testing.T) {
		s, _, _, _ := pricedServer(t)
		ar := othersAgent()
		ar.Agent.RuntimeURL = "http://runtime.test"
		s.agentEditors = &fakeAgentEditor{resp: ar}
		_, est := getAgentEstimate(t, s, "")
		if est.PriceStatus != costNotKnown || est.AmountUSD != nil || est.Answers.Model != nil ||
			est.Answers.PriceStatus != costNotKnown || est.Grading == nil || est.Grading.AmountUSD == nil {
			t.Fatalf("estimate = %+v", est)
		}
	})

	t.Run("the last run, on the same models", func(t *testing.T) {
		s, store, _, _ := pricedServer(t)
		_, first := getAgentEstimate(t, s, "")
		store.last = lastAgentRun{Calls: []lastAgentCall{
			{InteractionID: "i1", Model: *first.Answers.Model, Tokens: evalTokens{Input: 100}},
			{InteractionID: "i2", Model: *first.Answers.Model, Tokens: evalTokens{Input: 300}},
			{Model: *first.Grading.Model, Tokens: evalTokens{Output: 50}},
		}}
		_, est := getAgentEstimate(t, s, "")
		if est.Basis != basisLastRun || *est.Answers.AmountUSD != 0.2 || *est.Grading.AmountUSD != 0.05 {
			t.Fatalf("estimate = %+v answers %v grading %v", est, *est.Answers.AmountUSD, *est.Grading.AmountUSD)
		}
		// Another grading model: back to the length.
		_, other := getAgentEstimate(t, s, "?target_vendor=anthropic&target_model=claude-other")
		if other.Basis != basisLength || other.Code == first.Code {
			t.Fatalf("estimate = %+v, want the length and another code", other)
		}
	})

	t.Run("refusals", func(t *testing.T) {
		for name, tc := range map[string]struct {
			break_ func(*server, *fakeAgentEvalStore)
			status int
		}{
			"no suite":          {func(_ *server, f *fakeAgentEvalStore) { f.revision = 0 }, http.StatusBadRequest},
			"invalid suite":     {func(_ *server, f *fakeAgentEvalStore) { f.suite = json.RawMessage(`{}`) }, http.StatusBadRequest},
			"payer unreadable":  {func(s *server, _ *fakeAgentEvalStore) { s.evalSettings = &fakeEvalSettings{getErr: errors.New("x")} }, http.StatusInternalServerError},
			"ledger unreadable": {func(_ *server, f *fakeAgentEvalStore) { f.costErr = errors.New("x") }, http.StatusInternalServerError},
			"no key": {func(s *server, _ *fakeAgentEvalStore) {
				s.llm, _ = keyedModel(t, "")
				s.llmDispatch = scopedKeys{}
			}, http.StatusConflict},
			"cannot edit": {func(s *server, _ *fakeAgentEvalStore) {
				s.agentEditors = &fakeAgentEditor{resp: othersAgent(), refuse: true}
			}, http.StatusForbidden},
		} {
			s, store, jobs, _ := pricedServer(t)
			tc.break_(s, store)
			if rec, _ := getAgentEstimate(t, s, ""); rec.Code != tc.status {
				t.Errorf("%s: status = %d, body=%s, want %d", name, rec.Code, rec.Body, tc.status)
			}
			if len(jobs.enqueued) != 0 {
				t.Errorf("%s: an estimate started a run", name)
			}
		}
	})
}

func TestSubmitAgentEvalRun_Estimate(t *testing.T) {
	t.Run("no code", func(t *testing.T) {
		s, store, jobs, _ := pricedServer(t)
		if rec := submitAgentRun(s, `{}`); rec.Code != http.StatusPreconditionRequired || len(jobs.enqueued)+len(store.inserted) != 0 {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
		}
	})

	for name, change := range map[string]func(*server, *fakeAgentEvalStore){
		"a changed suite": func(_ *server, f *fakeAgentEvalStore) { f.suite, _ = json.Marshal(oneCaseDoc()) },
		"a changed payer": func(s *server, _ *fakeAgentEvalStore) {
			s.evalSettings = &fakeEvalSettings{payer: payerCollective}
		},
		"a changed model": func(s *server, _ *fakeAgentEvalStore) {
			ar := othersAgent()
			ar.Agent.PreferredVendor, ar.Agent.PreferredModel = "anthropic", "claude-other"
			s.agentEditors = &fakeAgentEditor{resp: ar}
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, store, jobs, _ := pricedServer(t)
			_, seen := getAgentEstimate(t, s, "")
			change(s, store)
			rec := submitAgentRun(s, `{"estimate_code":"`+seen.Code+`"}`)
			var body struct {
				Estimate agentEvalEstimate `json:"estimate"`
			}
			_ = json.Unmarshal(rec.Body.Bytes(), &body)
			if rec.Code != http.StatusConflict || body.Estimate.Code == "" || body.Estimate.Code == seen.Code || len(jobs.enqueued) != 0 {
				t.Fatalf("status = %d, body=%s, want a refusal with the new estimate", rec.Code, rec.Body)
			}
		})
	}

	t.Run("the estimate can't be made", func(t *testing.T) {
		s, store, jobs, _ := pricedServer(t)
		store.costErr = errors.New("x")
		if rec := submitAgentRun(s, `{"estimate_code":"abc"}`); rec.Code != http.StatusInternalServerError || len(jobs.enqueued) != 0 {
			t.Fatalf("status = %d", rec.Code)
		}
	})
}

func TestLastAgentRunPerCase(t *testing.T) {
	m := pricedModel{Vendor: "anthropic", Model: "claude-x"}
	dated := pricedModel{Vendor: "anthropic", Model: "claude-x-20260101"}
	answer := lastAgentCall{InteractionID: "i", Model: dated, Tokens: evalTokens{Input: 1, CacheWrite: 2, CacheRead: 3, Output: 4}}
	if a, _, ok := (lastAgentRun{Calls: []lastAgentCall{answer}}).perCase(&m, nil); !ok || a != answer.Tokens {
		t.Fatalf("a dated snapshot is the same model: %v %v", a, ok)
	}
	if _, _, ok := (lastAgentRun{Calls: []lastAgentCall{answer}}).perCase(&m, &m); ok {
		t.Fatal("a run that graded nothing says nothing about grading")
	}
	longer := pricedModel{Vendor: "anthropic", Model: "claude-x-mini"}
	if _, _, ok := (lastAgentRun{Calls: []lastAgentCall{{InteractionID: "i", Model: longer}}}).perCase(&m, nil); ok {
		t.Fatal("another model is not a snapshot")
	}
	// A Partner's runtime: its answers are not estimated.
	runtime := lastAgentRun{Calls: []lastAgentCall{{InteractionID: "i", Model: pricedModel{Vendor: vendorPartnerRuntime}}, {Model: m, Tokens: evalTokens{Input: 7}}}}
	if a, g, ok := runtime.perCase(nil, &m); !ok || a != (evalTokens{}) || g.Input != 7 {
		t.Fatalf("got %v %v %v", a, g, ok)
	}
}

func TestAgentRunCost(t *testing.T) {
	n := func(v int) *int { return &v }
	for name, tc := range map[string]struct {
		status  string
		u       agentRunUsage
		want    string
		actual  bool
		grading bool
	}{
		"running":                        {"running", agentRunUsage{Calls: n(1), Rows: 1, Sum: 1}, costPending, false, false},
		"before this":                    {"passed", agentRunUsage{}, costUnknown, false, false},
		"ledger behind":                  {"passed", agentRunUsage{Calls: n(2), Rows: 1}, costPending, false, false},
		"final":                          {"failed", agentRunUsage{Calls: n(2), Rows: 2, Sum: 1}, costFinal, true, false},
		"unpriced":                       {"passed", agentRunUsage{Calls: n(1), Rows: 1, Unpriced: 1}, costNoPriceSet, false, false},
		"runtime, graded":                {"passed", agentRunUsage{Calls: n(2), Rows: 2, Runtime: 1, Sum: 1}, costNotKnown, false, true},
		"runtime, no grading":            {"passed", agentRunUsage{Calls: n(1), Rows: 1, Runtime: 1}, costNotKnown, false, false},
		"runtime, no price":              {"passed", agentRunUsage{Calls: n(2), Rows: 2, Runtime: 1, Unpriced: 1}, costNotKnown, false, false},
		"runtime, no answers":            {"failed", agentRunUsage{Calls: n(0), PartnerRuntime: true}, costNotKnown, false, false},
		"runtime, none answered, graded": {"failed", agentRunUsage{Calls: n(1), PartnerRuntime: true, Rows: 1, Sum: 1}, costNotKnown, false, true},
		"runtime, still to go":           {"passed", agentRunUsage{Calls: n(3), Rows: 1, Runtime: 1}, costPending, false, false},
	} {
		got := agentRunCostOf(tc.status, tc.u)
		if got.Status != tc.want || (got.ActualUSD != nil) != tc.actual || (got.GradingUSD != nil) != tc.grading {
			t.Errorf("%s: %+v", name, got)
		}
	}
}

func TestAgentEvalRuns_Cost(t *testing.T) {
	s, store, _, _ := pricedServer(t)
	calls := 1
	store.status = "passed"
	store.listed = []agentRunListItem{{RunID: vUUID, Status: "passed"}}
	store.usage = map[string]agentRunUsage{vUUID: {Calls: &calls, Rows: 1, Sum: 0.5}}
	params := map[string]string{"id": vUUID, "run_id": vUUID}
	for _, h := range []http.HandlerFunc{s.handleListAgentEvalRuns, s.handleGetAgentEvalRun} {
		rec := httptest.NewRecorder()
		h(rec, ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs", "", vCaller, vSlug, params))
		if rec.Code != http.StatusOK || !containsAll(rec.Body.String(), `"cost":{"status":"final","actual_usd":0.5}`) {
			t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
		}
	}
	// A run still shows when its cost can't be read.
	store.costErr = errors.New("x")
	rec := httptest.NewRecorder()
	s.handleListAgentEvalRuns(rec, ctxReq(http.MethodGet, "/v1/agents/"+vUUID+"/evals/runs", "", vCaller, vSlug, params))
	if rec.Code != http.StatusOK || containsAll(rec.Body.String(), `"cost"`) {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
}

// Every call of a run is recorded on it, and each usage record names it.
func TestRunAgentEval_CountsItsCalls(t *testing.T) {
	for name, tc := range map[string]struct {
		key           string
		calls, failed int
	}{
		"answer and grading":        {"plat", 2, 0},
		"nothing billed, not known": {"", 0, 2},
	} {
		t.Run(name, func(t *testing.T) {
			srv, store := workerTestServer(t, fakeAccessResolver{resp: othersAgent()})
			srv.llm, _ = keyedModel(t, tc.key)
			args := jokeRunArgs(t)
			args.EvalsJSON = judgedSuite(t)
			args.AgentName, args.ResponseField = "gardening-guidance", "answer"
			if err := srv.runAgentEval(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			if store.calls != tc.calls || (store.failed == 0) != (tc.failed == 0) {
				t.Fatalf("calls = %d, failed = %d, want %d and %d", store.calls, store.failed, tc.calls, tc.failed)
			}
			usage := outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "llm.usage")
			if len(usage) != tc.calls {
				t.Fatalf("usage rows = %v", usage)
			}
			for _, u := range usage {
				if u["eval_run_id"] != "run-1" {
					t.Fatalf("usage does not name the run: %v", u)
				}
			}
		})
	}
}
