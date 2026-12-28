package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// A model call that fails is not an answer: it can never earn a pass, and a run
// that contains one can never authorise routing (ADR-0159 §2).

const (
	failSkillBody  = "SKILL-BODY-MARKER be warm."
	failCaseOne    = "CASE-ONE say hi"
	failCaseTwo    = "CASE-TWO say hi"
	failSuite      = `{"evals":[{"id":1,"prompt":"` + failCaseOne + `","checks":[{"type":"no_error"}]},{"id":2,"prompt":"` + failCaseTwo + `","checks":[{"type":"no_error"}]}]}`
	failTestHash   = "h1"
	failTestVendor = "anthropic"
	failTestModel  = "claude-haiku-4-5"
)

// evalModelCall says which part of a Silver run a request to the model belongs to.
type evalModelCall struct {
	decoys, trigger, withSkill bool
	body                       string
}

func (c evalModelCall) isCase() bool { return !c.decoys && !c.trigger }

// evalModel is a stand-in Anthropic endpoint that answers HTTP 500 to every
// call fail selects, and well-formed replies to the rest.
func evalModel(t *testing.T, fail func(evalModelCall) bool) *LLMClient {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := string(raw)
		call := evalModelCall{
			decoys:    strings.Contains(body, "near-miss"),
			trigger:   strings.Contains(body, "agent routing layer"),
			withSkill: strings.Contains(body, "SKILL-BODY-MARKER"),
			body:      body,
		}
		if fail(call) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"api_error","message":"down"}}`))
			return
		}
		text := "hello there"
		switch {
		case call.decoys:
			text = `{"decoys":["a decoy skill"]}`
		case call.trigger:
			text = `{"index":0,"evidence":"it greets"}`
		}
		reply, _ := json.Marshal(map[string]any{
			"type": "message", "model": failTestModel,
			"content": []map[string]string{{"type": "text", "text": text}},
			"usage":   map[string]int{"input_tokens": 1, "output_tokens": 1},
		})
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(reply)
	}))
	t.Cleanup(srv.Close)
	return &LLMClient{APIKey: "test-key", Model: failTestModel, Endpoint: srv.URL, HTTP: srv.Client()}
}

// completedRunsRouting derives routing candidates from what the Silver store
// recorded, as routingCandidateRowsSQL does in the database.
type completedRunsRouting struct {
	fakeSkillRoutingStore
	silver *fakeSilverStore
}

func (r completedRunsRouting) RoutingCandidateRows(context.Context, []string, string) ([]skillEvalCandidateRow, error) {
	var rows []skillEvalCandidateRow
	for _, c := range r.silver.completed {
		rows = append(rows, skillEvalCandidateRow{
			SkillID: vUUID, EvalID: "run-1", Status: c.status, Vendor: c.vendor, Model: c.model,
			ContentHash: c.contentHash, CaseCount: len(r.silver.cases), ModelEnabled: true,
			InputPerMTok: 1, OutputPerMTok: 5,
		})
	}
	return rows, nil
}

func runRoutingSweep(t *testing.T, llm *LLMClient) (*fakeSilverStore, *fakeRoutingCandidateStore) {
	t.Helper()
	st := &fakeSilverStore{evals: json.RawMessage(failSuite), evalsOK: true}
	rc := &fakeRoutingCandidateStore{sweepTotal: 1, stateFound: true}
	s := silverServer(st, &fakeEvalJobs{})
	s.llm = llm
	s.routingCandidates = rc
	s.skillRouting = completedRunsRouting{
		fakeSkillRoutingStore: fakeSkillRoutingStore{hashes: map[string]string{vUUID: failTestHash}},
		silver:                st,
	}
	s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
		ID: vUUID, Name: "greeter", Body: failSkillBody, RuntimeMode: "sovereign",
		Frontmatter: json.RawMessage(`{"description":"greets people"}`),
		Evals:       json.RawMessage(failSuite), ContentHash: failTestHash,
	}}
	// The threshold is low on purpose: one good case out of two clears it, so
	// only the failed call can stop the run from passing.
	if err := s.runSilver(context.Background(), SilverEvalArgs{
		RunID: "run-1", SkillID: vUUID, CollectiveID: "c-uuid", CollectiveSlug: "c0",
		CallerID: vCaller, AppliedThreshold: 0.4, RunKind: "routing", RoutingCandidateID: "cand-1",
		TargetVendor: failTestVendor, TargetModel: failTestModel,
	}); err != nil {
		t.Fatalf("runSilver: %v", err)
	}
	if len(st.completed) != 1 {
		t.Fatalf("want one completed run, got %+v", st.completed)
	}
	return st, rc
}

func TestRoutingSweep_FailedModelCallProvesNothing(t *testing.T) {
	cases := []struct {
		name string
		llm  func(t *testing.T) *LLMClient
		// failed lists the case ids whose skill leg got no answer.
		failed []int
	}{
		{"every call fails", func(t *testing.T) *LLMClient {
			return evalModel(t, func(evalModelCall) bool { return true })
		}, []int{1, 2}},
		{"only the case calls fail, trigger calls answer", func(t *testing.T) *LLMClient {
			return evalModel(t, evalModelCall.isCase)
		}, []int{1, 2}},
		{"one case of two fails", func(t *testing.T) *LLMClient {
			return evalModel(t, func(c evalModelCall) bool { return c.isCase() && strings.Contains(c.body, failCaseTwo) })
		}, []int{2}},
		{"only the baseline calls fail", func(t *testing.T) *LLMClient {
			return evalModel(t, func(c evalModelCall) bool { return c.isCase() && !c.withSkill })
		}, nil},
		{"no key for the model", func(*testing.T) *LLMClient { return nopLLM }, []int{1, 2}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st, rc := runRoutingSweep(t, tc.llm(t))
			if got := st.completed[0].status; got == "passed" {
				t.Errorf("a run with a failed model call finished %q", got)
			}
			if rc.provenModel != "" {
				t.Errorf("%s/%s was marked proven", rc.provenVendor, rc.provenModel)
			}
			if rc.statusSet != "dismissed" {
				t.Errorf("the sweep did not end: status set to %q, want dismissed", rc.statusSet)
			}
			for _, id := range tc.failed {
				for _, row := range st.cases {
					if row.CaseID == id && row.WithPasses > 0 {
						t.Errorf("case %d got no answer but scored %d/%d", id, row.WithPasses, row.Total)
					}
				}
			}
		})
	}
}

// The scorecard names the failed call, and a failed judge, trigger or decoy call
// fails the run even though the other calls answered.
func TestRunSilver_FailedCallIsReported(t *testing.T) {
	const judged = `{"evals":[{"id":1,"prompt":"` + failCaseOne + `","assertions":["greets"],"checks":[{"type":"no_error"}]}]}`
	cases := []struct {
		name  string
		suite string
		fail  func(evalModelCall) bool
		// want is the case's dispatch_error; empty when no case call failed.
		want string
	}{
		{"skill leg", failSuite, func(c evalModelCall) bool { return c.isCase() && c.withSkill },
			"the model call failed with the skill"},
		{"baseline leg", failSuite, func(c evalModelCall) bool { return c.isCase() && !c.withSkill },
			"the model call failed without the skill (baseline)"},
		{"judge", judged, func(c evalModelCall) bool { return strings.Contains(c.body, "You are grading") },
			"the model call to the judge failed"},
		{"trigger", failSuite, func(c evalModelCall) bool { return c.trigger }, ""},
		{"decoys, so the trigger gate is skipped", failSuite, func(c evalModelCall) bool { return c.decoys }, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := &fakeSilverStore{evals: json.RawMessage(tc.suite), evalsOK: true}
			s := silverServer(st, &fakeEvalJobs{})
			s.llm = evalModel(t, tc.fail)
			s.evalLoader = fakeEvalLoader{ok: true, data: evalSkillData{
				ID: vUUID, Name: "greeter", Body: failSkillBody, RuntimeMode: "sovereign",
				Frontmatter: json.RawMessage(`{"description":"greets people"}`),
				Evals:       json.RawMessage(tc.suite), ContentHash: failTestHash,
			}}
			// A threshold of zero: only the failed call can fail the run.
			if err := s.runSilver(context.Background(), SilverEvalArgs{
				RunID: "run-1", SkillID: vUUID, CollectiveID: "c-uuid", CollectiveSlug: "c0", CallerID: vCaller,
				TargetVendor: failTestVendor, TargetModel: failTestModel,
			}); err != nil {
				t.Fatalf("runSilver: %v", err)
			}
			if len(st.completed) != 1 || st.completed[0].status != "failed" {
				t.Fatalf("want one failed run, got %+v", st.completed)
			}
			if len(st.cases) == 0 {
				t.Fatal("no scorecard rows")
			}
			if got := st.cases[0].Results.DispatchError; got != tc.want {
				t.Errorf("dispatch_error = %q, want %q", got, tc.want)
			}
			if tc.want != "" && (st.cases[0].WithPasses != 0 || st.cases[0].WithoutPasses != 0) {
				t.Errorf("a case with a failed call scored: %+v", st.cases[0])
			}
		})
	}
}

// Control: with every call answered, the same suite passes and proves the model.
func TestRoutingSweep_AnsweredCallsProveTheModel(t *testing.T) {
	st, rc := runRoutingSweep(t, evalModel(t, func(evalModelCall) bool { return false }))
	if got := st.completed[0].status; got != "passed" {
		t.Errorf("status = %q, want passed", got)
	}
	if rc.provenVendor != failTestVendor || rc.provenModel != failTestModel {
		t.Errorf("proven = %q/%q, want %s/%s", rc.provenVendor, rc.provenModel, failTestVendor, failTestModel)
	}
}
