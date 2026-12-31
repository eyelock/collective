// Who pays for a test run of an agent (ADR-0177 §8, ADR-0156 §4).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// othersAgent belongs to another member than the runner.
func othersAgent() *registryAccessResponse {
	ar := allowedAccess("gardening-guidance")
	ar.Agent.OwnerPartner = "99999999-9999-9999-9999-999999999999"
	ar.Agent.SystemPrompt = "You advise on gardening."
	return ar
}

func judgedSuite(t *testing.T) json.RawMessage {
	t.Helper()
	raw, err := json.Marshal(evals.EvalsDoc{Evals: []evalCase{{ID: 1, Prompt: "hi", Assertions: []string{"greets"}}}})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestRunAgentEval_Payer(t *testing.T) {
	for name, tc := range map[string]struct {
		payer              string // as queued
		collectiveKey      string
		key                string // the key both calls must be made with
		wantPayer, ownedBy string
	}{
		"member":                        {payerMember, "coll-key", "own-key", payerMember, vCaller},
		"queued before payers, member":  {"", "coll-key", "own-key", payerMember, vCaller},
		"collective":                    {payerCollective, "coll-key", "coll-key", payerCollective, ""},
		"collective, on the platform's": {payerCollective, "", "plat", payerCollective, ""},
	} {
		t.Run(name, func(t *testing.T) {
			srv, _ := workerTestServer(t, fakeAccessResolver{resp: othersAgent()})
			llm, used := keyedModel(t, "plat")
			srv.llm = llm
			srv.llmDispatch = scopedKeys{own: map[string]string{vCaller: "own-key"}, collective: tc.collectiveKey}
			args := jokeRunArgs(t)
			args.EvalsJSON, args.Payer = judgedSuite(t), tc.payer
			if err := srv.runAgentEval(context.Background(), args); err != nil {
				t.Fatal(err)
			}
			if want := []string{tc.key, tc.key}; !slices.Equal(*used, want) {
				t.Fatalf("keys used = %v, want %v for the answer and the grading", *used, want)
			}
			got := outboxPayloads(t, srv.outbox.(*fakeOutboxStore), "llm.usage")
			if len(got) != 2 {
				t.Fatalf("usage records = %v, want the answer's and the grading's", got)
			}
			for _, p := range got {
				if p["payer"] != tc.wantPayer || p["owner_partner"] != tc.ownedBy || p["caller_partner"] != vCaller {
					t.Errorf("usage = %v, want payer %q, owner %q", p, tc.wantPayer, tc.ownedBy)
				}
			}
		})
	}
}

// A live ask names the agent's owner and no payer, as before.
func TestLiveAskUsageHasNoPayer(t *testing.T) {
	ob := &fakeOutboxStore{}
	s := &server{logger: discardLogger(), outbox: ob}
	s.emitLLMUsage(context.Background(), "c", "i", registryAgent{ID: vUUID, OwnerPartner: "owner"}, vCaller,
		"2026-01-01T00:00:00Z", &LLMResponse{Vendor: "anthropic", Model: "m"})
	got := outboxPayloads(t, ob, "llm.usage")
	if _, has := got[0]["payer"]; has || got[0]["owner_partner"] != "owner" {
		t.Fatalf("usage = %v", got[0])
	}
}

func TestSubmitAgentEvalRun_Payer(t *testing.T) {
	const own, collective = "own-key", "coll-key"
	noAssertions, _ := json.Marshal(oneCaseDoc())
	for name, tc := range map[string]struct {
		payer         string
		collectiveKey string
		ownKey        string
		runtime       bool
		suite         json.RawMessage
		status        int
		says          string
	}{
		"member, own key":                      {payerMember, "", own, false, noAssertions, http.StatusAccepted, ""},
		"member, collective key":               {payerMember, collective, "", false, noAssertions, http.StatusAccepted, ""},
		"collective, collective key":           {payerCollective, collective, "", false, noAssertions, http.StatusAccepted, ""},
		"member, no key":                       {payerMember, "", "", false, noAssertions, http.StatusConflict, "Add your own"},
		"collective, only the runner's own":    {payerCollective, "", own, false, noAssertions, http.StatusConflict, "Your own key is not used"},
		"hosted agent, checks only, no key":    {payerMember, "", "", true, noAssertions, http.StatusAccepted, ""},
		"hosted agent, judged, no key":         {payerMember, "", "", true, judgedSuite(t), http.StatusConflict, "no working"},
		"hosted agent, judged, collective key": {payerCollective, collective, "", true, judgedSuite(t), http.StatusAccepted, ""},
	} {
		t.Run(name, func(t *testing.T) {
			ar := othersAgent()
			if tc.runtime {
				ar.Agent.RuntimeURL = "http://runtime.test"
			}
			store := &fakeAgentEvalStore{suite: tc.suite, revision: 1}
			jobs := &fakeAgentEvalJobs{}
			s := submitServer(fakeAccessResolver{resp: ar}, store, jobs, fakeAgentEvalFixtures{})
			s.llm, _ = keyedModel(t, "")
			s.llmDispatch = scopedKeys{own: map[string]string{vCaller: tc.ownKey}, collective: tc.collectiveKey}
			if tc.ownKey == "" {
				s.llmDispatch = scopedKeys{collective: tc.collectiveKey}
			}
			s.evalSettings = &fakeEvalSettings{payer: tc.payer}

			rec := httptest.NewRecorder()
			s.handleSubmitAgentEvalRun(rec, ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID}))
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.says) {
				t.Fatalf("status = %d, body=%s, want %d saying %q", rec.Code, rec.Body, tc.status, tc.says)
			}
			if tc.status != http.StatusAccepted {
				if len(store.inserted) != 0 || len(jobs.enqueued) != 0 {
					t.Fatalf("a refused run was started: %v", store.inserted)
				}
				return
			}
			if store.inserted[0].Payer != tc.payer || jobs.enqueued[0].Payer != tc.payer {
				t.Fatalf("stored %q, queued %q, want %q", store.inserted[0].Payer, jobs.enqueued[0].Payer, tc.payer)
			}
		})
	}
}

// Who pays can't be read: assuming the member could spend a key the collective
// meant to spare.
func TestSubmitAgentEvalRun_PayerUnreadable(t *testing.T) {
	jobs := &fakeAgentEvalJobs{}
	s := submitServer(fakeAccessResolver{resp: othersAgent()}, storedStore(), jobs, fakeAgentEvalFixtures{})
	s.evalSettings = &fakeEvalSettings{getErr: context.DeadlineExceeded}
	rec := httptest.NewRecorder()
	s.handleSubmitAgentEvalRun(rec, ctxReq(http.MethodPost, "/v1/agents/"+vUUID+"/evals/runs", "{}", vCaller, vSlug, map[string]string{"id": vUUID}))
	if rec.Code != http.StatusInternalServerError || len(jobs.enqueued) != 0 {
		t.Fatalf("status = %d, enqueued %v", rec.Code, jobs.enqueued)
	}
}

// Postgres refuses a NUL character, so a case that holds one is never recorded
// and the next attempt pays for it again.
func TestRunAgentEval_CaseHoldsNoNUL(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: othersAgent()})
	calls := 0
	srv.llm = countingLLM(t, &calls, func(w http.ResponseWriter, _ *http.Request) {
		// The same text answers, then grades with a NUL in its evidence.
		text := "soil\x00 {\"verdicts\":[{\"index\":0,\"passed\":true,\"evidence\":\"a\\u0000b\"}]}"
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type": "message", "model": "m",
			"content": []map[string]string{{"type": "text", "text": text}},
			"usage":   map[string]int{"input_tokens": 1, "output_tokens": 1},
		})
	})
	args := jokeRunArgs(t)
	args.EvalsJSON = judgedSuite(t)
	if err := srv.runAgentEval(context.Background(), args); err != nil {
		t.Fatal(err)
	}
	got := store.cases[1]
	if !strings.HasPrefix(got.Output, "soil {") || strings.ContainsRune(got.Output, 0) {
		t.Fatalf("output = %q", got.Output)
	}
	if len(got.Results.AssertionResults) != 1 || got.Results.AssertionResults[0].Evidence != "ab" {
		t.Fatalf("assertions = %+v, want the evidence without its NUL", got.Results.AssertionResults)
	}
}

// A job stopped during grading stores no grade, so the next attempt judges the
// answer it kept.
func TestGradeAgentEvalCase_StoppedDuringGradingStoresNoGrade(t *testing.T) {
	srv, store := workerTestServer(t, fakeAccessResolver{resp: othersAgent()})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	srv.llm = countingLLM(t, &calls, func(w http.ResponseWriter, _ *http.Request) {
		cancel()
		w.WriteHeader(http.StatusInternalServerError)
	})
	harness := agentJudgeHarness(vCaller, "", "")
	row := agentEvalCaseRow{CaseID: 1, Output: "kept"}
	err := srv.gradeAgentEvalCase(ctx, jokeRunArgs(t), harness, srv.resolveLLM(ctx, harness, "c-uuid", vCaller, ""),
		evalCase{ID: 1, Assertions: []string{"greets"}}, &row)
	if !errors.Is(err, context.Canceled) || calls != 1 || len(store.cases) != 0 {
		t.Fatalf("err = %v, calls = %d, stored = %+v", err, calls, store.cases)
	}
}
