package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// maxCostRefusalBody is what a refused start answers.
type maxCostRefusalBody struct {
	Error    string `json:"error"`
	Estimate *struct {
		AmountUSD *float64 `json:"amount_usd"`
		Code      string   `json:"estimate_code"`
	} `json:"estimate"`
}

func TestMaxCost_AgentRun(t *testing.T) {
	onRuntime := func(s *server, _ *fakeEvalCosts) {
		ar := othersAgent()
		ar.Agent.RuntimeURL = "http://runtime.test"
		s.agentEditors = &fakeAgentEditor{resp: ar}
	}
	unpriced := func(_ *server, c *fakeEvalCosts) { c.unpriced = true }
	for name, tc := range map[string]struct {
		setup  func(*server, *fakeEvalCosts)
		max    string
		status int
		says   string
	}{
		"under the maximum":      {nil, `1000`, http.StatusAccepted, ""},
		"null is no maximum":     {nil, `null`, http.StatusAccepted, ""},
		"over the maximum":       {nil, `0.000001`, http.StatusConflict, "is over the maximum, $0.000001"},
		"a maximum of nothing":   {nil, `0`, http.StatusConflict, "over the maximum, $0."},
		"no price":               {unpriced, `1000`, http.StatusConflict, noPriceCost},
		"a Partner's runtime":    {onRuntime, `1000`, http.StatusConflict, unknownRuntimeCost},
		"negative":               {nil, `-1`, http.StatusBadRequest, "max_cost_usd"},
		"not a number":           {nil, `"2"`, http.StatusBadRequest, "max_cost_usd"},
		"too large to be a cost": {nil, `1e999`, http.StatusBadRequest, "max_cost_usd"},
	} {
		t.Run(name, func(t *testing.T) {
			s, store, jobs, costs := pricedServer(t)
			if tc.setup != nil {
				tc.setup(s, costs)
			}
			_, est := getAgentEstimate(t, s, "")
			rec := submitAgentRun(s, `{"estimate_code":"`+est.Code+`","max_cost_usd":`+tc.max+`}`)
			if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.says) {
				t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
			}
			started := tc.status == http.StatusAccepted
			if (len(jobs.enqueued) == 1) != started || (len(store.inserted) == 1) != started {
				t.Fatalf("enqueued %d, inserted %d", len(jobs.enqueued), len(store.inserted))
			}
			if tc.status == http.StatusConflict {
				var body maxCostRefusalBody
				if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil || body.Estimate == nil || body.Estimate.Code != est.Code {
					t.Fatalf("refusal = %s, want the estimate", rec.Body)
				}
			}
		})
	}
}

// Every way a member starts a skill run takes the maximum.
func TestMaxCost_SkillRuns(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	for name, tc := range map[string]struct {
		unpriced bool
		max      string
		status   int
		says     string
	}{
		"over the maximum": {false, `0`, http.StatusConflict, "over the maximum"},
		"no price":         {true, `1000`, http.StatusConflict, noPriceCost + failTestModel},
		"not a number":     {false, `true`, http.StatusBadRequest, "max_cost_usd"},
	} {
		for _, tier := range []string{tierBronze, tierSilver, tierGold} {
			t.Run(name+" "+tier, func(t *testing.T) {
				s, _, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice(), unpriced: tc.unpriced}, &fakeEvalSettings{})
				rows := &fakeSkillEvalStore{id: "e1"}
				s.skillEvals = rows
				gold := &fakeGoldStore{
					getTarget:   dueTarget{TargetID: accessChild, SkillID: vUUID, CollectiveID: "c-uuid", Vendor: anthropicVendor, Model: failTestModel, SpendCapCents: 500},
					getTargetOK: true,
					hashes:      map[string]string{vUUID: "h"},
					hashFound:   map[string]bool{vUUID: true},
				}
				s.gold = gold
				query := "tier=" + tier
				if tier == tierGold {
					query += "&target_id=" + accessChild
				}
				code := estimateCode(s, vUUID, query)
				body := `{"tier":"` + tier + `","estimate_code":"` + code + `","max_cost_usd":` + tc.max + `}`
				rec := httptest.NewRecorder()
				before := len(*used)
				if tier == tierGold {
					r := silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/gold/targets/"+accessChild+"/run", body, vUUID)
					r.SetPathValue("target_id", accessChild)
					s.handleGoldRunTargetNow(rec, r)
				} else {
					s.handleEvalRunSubmit(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs?bypass=1", body, vUUID))
				}
				if rec.Code != tc.status || !strings.Contains(rec.Body.String(), tc.says) {
					t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
				}
				if len(jobs.enqueued) != 0 || rows.row.Kind != "" || len(*used) != before {
					t.Fatalf("a refused run cost something: %d jobs, row %q", len(jobs.enqueued), rows.row.Kind)
				}
			})
		}
	}
}

func TestSkillRunCasesSayWhy(t *testing.T) {
	s := accessServer(t, mayRead)
	s.silver = &fakeSilverStore{
		runOK: true, run: runDetail{RunID: accessChild, Status: evals.StatusFailed},
		runCases: []caseDetail{
			{CaseID: 1, WithPasses: 1, Total: 1},
			{CaseID: 2, Total: 1, Results: evals.CaseResults{AssertionResults: []evals.AssertionResult{{Text: "names a plant", Evidence: "it names none"}}}},
			{CaseID: 3, Total: 1, Results: evals.CaseResults{DispatchError: "the model did not answer"}},
		},
	}
	rec := httptest.NewRecorder()
	r := silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/runs/"+accessChild, "", vUUID)
	r.SetPathValue("run_id", accessChild)
	s.handleGetRun(rec, r)
	var run runDetail
	if err := json.Unmarshal(rec.Body.Bytes(), &run); err != nil || len(run.Cases) != 3 {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body)
	}
	got := []string{run.Cases[0].Reason, run.Cases[1].Reason, run.Cases[2].Reason}
	want := []string{"", "assertion not met: names a plant (it names none)", "the model did not answer"}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("reasons = %q, want %q", got, want)
		}
	}
}
