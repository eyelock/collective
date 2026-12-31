package main

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// The estimate before a skill run and the actual cost after it (ADR-0156 §4).

// fakeEvalCosts is the price book and the usage ledger.
type fakeEvalCosts struct {
	price         evalPrice
	unpriced      bool
	last          evalTokens
	lastFound     bool
	calls, failed int
	recorded      []string
	askedKind     string
	costs         map[string]evalRunCost
}

func (f *fakeEvalCosts) EvalPrice(context.Context, string, string) (evalPrice, bool, error) {
	return f.price, !f.unpriced, nil
}

func (f *fakeEvalCosts) LastRunTokens(_ context.Context, _, _, kind string, _ pricedModel) (evalTokens, bool, error) {
	f.askedKind = kind
	return f.last, f.lastFound, nil
}

func (f *fakeEvalCosts) AddRunCalls(_ context.Context, runID string, calls, failed int) error {
	f.recorded = append(f.recorded, runID)
	f.calls, f.failed = f.calls+calls, f.failed+failed
	return nil
}

func (f *fakeEvalCosts) RunCosts(context.Context, string, []string) (map[string]evalRunCost, error) {
	return f.costs, nil
}

func dollarPrice() evalPrice { return evalPrice{Input: 1, CacheWrite: 1, CacheRead: 1, Output: 10} }

// estimateServer is a server with a priced model and a two-key skill suite.
func estimateServer(llm *LLMClient, costs *fakeEvalCosts, settings *fakeEvalSettings) (*server, *fakeSilverStore, *fakeEvalJobs) {
	s, st, jobs := silverPayerServer(llm, payerKeys(runnersKey, collectivesKey), settings)
	s.evalCosts = costs
	s.skillEvals = &fakeSkillEvalStore{id: "e1"}
	sk := ownerTestSkill()
	sk.data.Evals = json.RawMessage(failSuite)
	s.evalLoader = sk
	return s, st, jobs
}

func getEstimate(t *testing.T, s *server, query string) (skillEvalEstimate, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	s.handleEvalEstimate(rec, silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/estimate?"+query, "", vUUID))
	var est skillEvalEstimate
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &est); err != nil {
			t.Fatalf("decode estimate: %v: %s", err, rec.Body.String())
		}
	}
	return est, rec
}

// estimateCode is the code a member gets from the estimate before a run; "" when
// the server gives no estimate (no key, no access).
func estimateCode(s *server, skillID, query string) string {
	rec := httptest.NewRecorder()
	s.handleEvalEstimate(rec, silverReq(http.MethodGet, "/v1/skills/"+skillID+"/evals/estimate?"+query, "", skillID))
	var est skillEvalEstimate
	_ = json.Unmarshal(rec.Body.Bytes(), &est)
	return est.Code
}

// withCode gives a run request the code of the estimate its member saw.
func withCode(s *server, r *http.Request, query string) *http.Request {
	code := estimateCode(s, r.PathValue("id"), query)
	r.Body = io.NopCloser(strings.NewReader(`{"estimate_code":"` + code + `"}`))
	return r
}

// A run a member starts with no code is refused on all three routes, apart
// from a changed estimate, and nothing starts.
func TestEvalEstimate_RunNeedsACode(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	s, st, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{})
	bronzeRows := &fakeSkillEvalStore{id: "e1"}
	s.skillEvals = bronzeRows
	s.gold = &fakeGoldStore{
		getTarget:   dueTarget{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", Vendor: anthropicVendor, Model: failTestModel, SpendCapCents: 500},
		getTargetOK: true,
		hashes:      map[string]string{vUUID: "h"},
		hashFound:   map[string]bool{vUUID: true},
	}
	gold := httptest.NewRecorder()
	r := silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/gold/targets/t1/run", "", vUUID)
	r.SetPathValue("target_id", "t1")
	s.handleGoldRunTargetNow(gold, r)

	for name, rec := range map[string]*httptest.ResponseRecorder{
		"bronze": startRun(s, tierBronze, ""), "silver": startRun(s, tierSilver, ""), "gold": gold,
	} {
		if rec.Code != http.StatusPreconditionRequired || !strings.Contains(rec.Body.String(), estimateRequired) {
			t.Errorf("%s: HTTP %d, want 428: %s", name, rec.Code, rec.Body.String())
		}
	}
	if len(*used) != 0 || len(jobs.enqueued) != 0 || st.insertRow.SkillID != "" || bronzeRows.row.SkillID != "" {
		t.Errorf("a refused run started: calls %v, jobs %v", *used, jobs.enqueued)
	}
}

func startRun(s *server, tier, code string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(map[string]string{"tier": tier, "estimate_code": code})
	rec := httptest.NewRecorder()
	s.handleEvalRunSubmit(rec, silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/evals/runs?bypass=1", string(body), vUUID))
	return rec
}

func TestEvalEstimate_AmountModelsAndPayer(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	s, _, _ := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{payer: payerCollective})

	est, rec := getEstimate(t, s, "tier=silver")
	if rec.Code != http.StatusOK {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	if est.AmountUSD == nil || *est.AmountUSD <= 0 || est.PriceStatus != costEstimated {
		t.Errorf("amount = %v (%s), want a dollar amount", est.AmountUSD, est.PriceStatus)
	}
	if est.AnswerModel.Model != failTestModel || est.GradingModel == nil || est.GradingModel.Model != failTestModel {
		t.Errorf("models = %+v, %+v", est.AnswerModel, est.GradingModel)
	}
	if est.Payer != payerCollective || est.KeySource != keySourceCollective {
		t.Errorf("payer = %q, key = %q", est.Payer, est.KeySource)
	}
	if est.Basis != basisLength || est.Code == "" {
		t.Errorf("basis = %q, code = %q", est.Basis, est.Code)
	}
	if len(*used) != 0 || len(billedRecords(t, s.outbox)) != 0 {
		t.Errorf("an estimate made a model call: %v", *used)
	}

	bronze, _ := getEstimate(t, s, "tier=bronze")
	if bronze.GradingModel != nil || bronze.Cases != 1 || bronze.Code == est.Code {
		t.Errorf("bronze estimate = %+v", bronze)
	}
}

// The first estimate counts the full answer allowance of every call a run makes.
func TestEvalEstimate_CountsEveryCall(t *testing.T) {
	llm, used := keyedModel(t, platformsKey)
	s, _, jobs := estimateServer(llm, &fakeEvalCosts{price: evalPrice{Output: 1e6 / float64(defaultMaxTokens)}}, &fakeEvalSettings{})
	est, _ := getEstimate(t, s, "tier=silver")
	if rec := startRun(s, "silver", est.Code); rec.Code != http.StatusAccepted {
		t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
	}
	runQueued(t, s, jobs)
	// At one dollar a full answer, the amount is the number of calls.
	if est.AmountUSD == nil || math.Abs(*est.AmountUSD-float64(len(*used))) > 1e-9 {
		t.Errorf("estimate counts %v calls, the run made %d", est.AmountUSD, len(*used))
	}
}

func TestEvalEstimate_LastRunTokensPerCase(t *testing.T) {
	llm, _ := keyedModel(t, platformsKey)
	costs := &fakeEvalCosts{price: dollarPrice(), lastFound: true, last: evalTokens{Input: 1000, Output: 100}}
	s, _, _ := estimateServer(llm, costs, &fakeEvalSettings{})
	est, _ := getEstimate(t, s, "tier=silver")
	want := float64(est.Cases) * (1000 + 100*10) / 1e6
	if est.Basis != basisLastRun || est.AmountUSD == nil || math.Abs(*est.AmountUSD-want) > 1e-12 {
		t.Errorf("estimate = %v (%s), want %v", est.AmountUSD, est.Basis, want)
	}
}

func TestEvalEstimate_NoPriceIsNeverZero(t *testing.T) {
	llm, _ := keyedModel(t, platformsKey)
	s, _, _ := estimateServer(llm, &fakeEvalCosts{unpriced: true}, &fakeEvalSettings{})
	for _, tier := range []string{"bronze", "silver"} {
		_, rec := getEstimate(t, s, "tier="+tier)
		body := rec.Body.String()
		if !strings.Contains(body, `"amount_usd":null`) || !strings.Contains(body, `"price_status":"no_price_set"`) {
			t.Errorf("%s: %s", tier, body)
		}
	}
}

func TestEvalEstimate_NoKeySaysWhy(t *testing.T) {
	llm, _ := keyedModel(t, "")
	s, _, _ := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{payer: payerCollective})
	s.llmDispatch = payerKeys(runnersKey, "")
	_, rec := getEstimate(t, s, "tier=silver")
	assertRefused(t, rec, payerCollective)
}

// A start is refused, with the new estimate, when the suite, the model or the
// payer is no longer what the member saw. It runs when nothing changed.
func TestEvalEstimate_StartChecksTheCode(t *testing.T) {
	changes := map[string]func(s *server, st *fakeSilverStore, settings *fakeEvalSettings){
		"nothing": nil,
		"payer":   func(_ *server, _ *fakeSilverStore, settings *fakeEvalSettings) { settings.payer = payerCollective },
		"model":   func(s *server, _ *fakeSilverStore, _ *fakeEvalSettings) { s.llm.Model = "claude-sonnet-4-5" },
		"suite": func(s *server, st *fakeSilverStore, _ *fakeEvalSettings) {
			st.evals = json.RawMessage(`{"skill_name":"p","evals":[{"id":1,"prompt":"another","assertions":["a"]}]}`)
			sk := ownerTestSkill()
			sk.data.Frontmatter = json.RawMessage(`{"name":"other","description":"Another thing"}`)
			s.evalLoader = sk
		},
	}
	for _, tier := range []string{"bronze", "silver"} {
		for name, change := range changes {
			t.Run(tier+" "+name, func(t *testing.T) {
				llm, used := keyedModel(t, platformsKey)
				settings := &fakeEvalSettings{}
				s, st, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, settings)
				est, rec := getEstimate(t, s, "tier="+tier)
				if rec.Code != http.StatusOK {
					t.Fatalf("estimate: HTTP %d: %s", rec.Code, rec.Body.String())
				}
				if change != nil {
					change(s, st, settings)
				}
				rec = startRun(s, tier, est.Code)
				if change == nil {
					if rec.Code != http.StatusOK && rec.Code != http.StatusAccepted {
						t.Fatalf("unchanged run refused: HTTP %d: %s", rec.Code, rec.Body.String())
					}
					return
				}
				var out struct {
					Error    string            `json:"error"`
					Estimate skillEvalEstimate `json:"estimate"`
				}
				if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
					t.Fatalf("decode: %v", err)
				}
				if rec.Code != http.StatusConflict || out.Error != estimateChanged || out.Estimate.Code == est.Code || out.Estimate.Code == "" {
					t.Fatalf("HTTP %d: %s", rec.Code, rec.Body.String())
				}
				if len(*used) != 0 || len(jobs.enqueued) != 0 || st.insertRow.SkillID != "" {
					t.Errorf("a refused run started: calls %v, jobs %v", *used, jobs.enqueued)
				}
			})
		}
	}
}

// A hand-started Gold check takes the same code.
func TestEvalEstimate_GoldRunNow(t *testing.T) {
	llm, _ := keyedModel(t, platformsKey)
	settings := &fakeEvalSettings{}
	s, _, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, settings)
	s.gold = &fakeGoldStore{
		getTarget:   dueTarget{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", Vendor: anthropicVendor, Model: failTestModel, SpendCapCents: 500},
		getTargetOK: true,
		hashes:      map[string]string{vUUID: "h"},
		hashFound:   map[string]bool{vUUID: true},
	}
	est, rec := getEstimate(t, s, "tier=gold&target_id="+goldTargetID)
	if rec.Code != http.StatusOK || est.Code == "" {
		t.Fatalf("estimate: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	run := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		r := silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/gold/targets/t1/run", `{"estimate_code":"`+est.Code+`"}`, vUUID)
		r.SetPathValue("target_id", "t1")
		s.handleGoldRunTargetNow(rec, r)
		return rec
	}
	settings.payer = payerCollective
	if rec := run(); rec.Code != http.StatusConflict || len(jobs.enqueued) != 0 {
		t.Fatalf("changed payer: HTTP %d: %s", rec.Code, rec.Body.String())
	}
	settings.payer = payerMember
	if rec := run(); rec.Code != http.StatusAccepted {
		t.Fatalf("unchanged: HTTP %d: %s", rec.Code, rec.Body.String())
	}
}

// A run records its calls under its own id, which is what its cost is read by.
func TestEvalRunCalls(t *testing.T) {
	for _, tier := range []string{"bronze", "silver"} {
		t.Run(tier, func(t *testing.T) {
			llm, used := keyedModel(t, platformsKey)
			costs := &fakeEvalCosts{price: dollarPrice()}
			s, _, jobs := estimateServer(llm, costs, &fakeEvalSettings{})
			evalStore := &fakeSkillEvalStore{id: "e1"}
			s.skillEvals = evalStore
			startRun(s, tier, estimateCode(s, vUUID, "tier="+tier))
			wantID := "run-1"
			if tier == "silver" {
				runQueued(t, s, jobs)
			} else {
				wantID = evalStore.row.ID
			}
			if costs.calls != len(*used) || costs.failed != 0 || costs.calls == 0 {
				t.Errorf("recorded %d calls (%d failed), made %d", costs.calls, costs.failed, len(*used))
			}
			for _, ev := range s.outbox.(*fakeOutboxStore).events {
				if ev.eventType == "llm.usage" && !strings.Contains(string(ev.payload), `"eval_run_id":"`+wantID+`"`) {
					t.Errorf("usage record doesn't name run %q: %s", wantID, ev.payload)
				}
			}
		})
	}
}

func TestEvalRunCost(t *testing.T) {
	n := func(v int) *int { return &v }
	for _, c := range []struct {
		name           string
		calls          *int
		rows, unpriced int
		status         string
		amount         bool
	}{
		{"all calls in the ledger", n(3), 3, 0, costFinal, true},
		{"the ledger is behind", n(3), 2, 0, costPending, false},
		{"one call has no price", n(3), 3, 1, costNoPriceSet, false},
		{"a run that made no call", n(0), 0, 0, costFinal, true},
		{"a run from before", nil, 0, 0, costUnknown, false},
	} {
		got := runCostOf(c.calls, c.rows, c.unpriced, 0.5)
		if got.Status != c.status || (got.ActualUSD != nil) != c.amount {
			t.Errorf("%s: %+v", c.name, got)
		}
	}
}

func TestEvalRunCost_ShownOnAFinishedRun(t *testing.T) {
	amount := 0.25
	llm, _ := keyedModel(t, platformsKey)
	s, st, _ := estimateServer(llm, &fakeEvalCosts{costs: map[string]evalRunCost{vUUID: {Status: costFinal, ActualUSD: &amount}}}, &fakeEvalSettings{})
	st.run, st.runOK = runDetail{RunID: vUUID, Status: evals.StatusPassed}, true
	st.runs = []runListItem{{RunID: vUUID, Status: evals.StatusPassed}}

	r := silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/runs/"+vUUID, "", vUUID)
	r.SetPathValue("run_id", vUUID)
	rec := httptest.NewRecorder()
	s.handleGetRun(rec, r)
	list := httptest.NewRecorder()
	s.handleListRuns(list, silverReq(http.MethodGet, "/v1/skills/"+vUUID+"/evals/runs", "", vUUID))
	for _, body := range []string{rec.Body.String(), list.Body.String()} {
		if !strings.Contains(body, `"cost":{"status":"final","actual_usd":0.25}`) {
			t.Errorf("no actual cost: %s", body)
		}
	}
}

// A case the judge fails without saying why still gives a reason.
func TestEvalCaseAlwaysGivesAReason(t *testing.T) {
	got := evals.AssertionResults([]string{"a", "b"}, []evals.JudgeVerdict{{Index: 0}, {Index: 1, Passed: true}}, true)
	if got[0].Evidence == "" || got[1].Evidence != "" {
		t.Errorf("results = %+v", got)
	}
}

// A Gold estimate without a target's id is the caller's mistake.
func TestEvalEstimate_GoldNeedsATargetID(t *testing.T) {
	llm, _ := keyedModel(t, platformsKey)
	s, _, _ := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{})
	goldEstimateServer(s)
	for name, query := range map[string]string{"missing": "tier=gold", "malformed": "tier=gold&target_id=abc"} {
		_, rec := getEstimate(t, s, query)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "target_id") {
			t.Errorf("%s: HTTP %d: %s", name, rec.Code, rec.Body.String())
		}
	}
}

// goldTargetID is the id of the target goldEstimateServer adds.
const goldTargetID = "7f0c5a52-9d3e-4c1b-8a2f-6b1d9e4c3a10"

// goldEstimateServer adds a Gold target to estimateServer.
func goldEstimateServer(s *server) {
	s.gold = &fakeGoldStore{
		getTarget:   dueTarget{TargetID: "t1", SkillID: vUUID, CollectiveID: "c-uuid", Vendor: anthropicVendor, Model: failTestModel, SpendCapCents: 500},
		getTargetOK: true,
		hashes:      map[string]string{vUUID: "h"},
		hashFound:   map[string]bool{vUUID: true},
	}
}

func startGold(s *server, code string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	r := silverReq(http.MethodPost, "/v1/skills/"+vUUID+"/gold/targets/t1/run", `{"estimate_code":"`+code+`"}`, vUUID)
	r.SetPathValue("target_id", "t1")
	s.handleGoldRunTargetNow(rec, r)
	return rec
}

func startTier(s *server, tier, code string) *httptest.ResponseRecorder {
	if tier == tierGold {
		return startGold(s, code)
	}
	return startRun(s, tier, code)
}

// A key removed after the estimate is named as the reason, not as a change.
func TestEvalEstimate_KeyRemovedAfterwards(t *testing.T) {
	for _, tier := range []string{tierBronze, tierSilver, tierGold} {
		t.Run(tier, func(t *testing.T) {
			llm, used := keyedModel(t, platformsKey)
			s, _, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{})
			goldEstimateServer(s)
			est, rec := getEstimate(t, s, "tier="+tier+"&target_id="+goldTargetID)
			if rec.Code != http.StatusOK {
				t.Fatalf("estimate: HTTP %d: %s", rec.Code, rec.Body.String())
			}
			s.llm.APIKey, s.llmDispatch = "", payerKeys("", "")
			rec = startTier(s, tier, est.Code)
			assertRefused(t, rec, payerMember)
			if strings.Contains(rec.Body.String(), estimateChanged) || len(*used) != 0 || len(jobs.enqueued) != 0 {
				t.Errorf("answer %s, calls %v, jobs %v", rec.Body.String(), *used, jobs.enqueued)
			}
		})
	}
}

// A skill that fails the spec makes no call, so it is checked with no key.
func TestEvalEstimate_SpecFailureNeedsNoKey(t *testing.T) {
	llm, used := keyedModel(t, "")
	s, _, _ := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{})
	s.llmDispatch = payerKeys("", "")
	sk := ownerTestSkill()
	sk.data.Frontmatter = json.RawMessage(`{}`)
	s.evalLoader = sk
	rec := startRun(s, tierBronze, "")
	coded := startRun(s, tierBronze, "an-earlier-code")
	for _, r := range []*httptest.ResponseRecorder{rec, coded} {
		if r.Code != http.StatusOK || !strings.Contains(r.Body.String(), "skill spec") {
			t.Errorf("HTTP %d: %s", r.Code, r.Body.String())
		}
	}
	if len(*used) != 0 {
		t.Errorf("made calls: %v", *used)
	}
}

// writeDenied lets a caller read a skill but not change it.
type writeDenied struct{}

func (writeDenied) HasPermission(_ context.Context, _, _, permission, _, _ string) (bool, error) {
	return permission == "skill:read", nil
}

func TestEvalEstimate_NeedsTheRightToStartARun(t *testing.T) {
	llm, _ := keyedModel(t, platformsKey)
	s, _, _ := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, &fakeEvalSettings{})
	s.perms = &writeDenied{}
	for _, tier := range []string{tierBronze, tierSilver} {
		if _, rec := getEstimate(t, s, "tier="+tier); rec.Code != http.StatusNotFound {
			t.Errorf("%s: a reader got HTTP %d: %s", tier, rec.Code, rec.Body.String())
		}
	}
}

// The payer and the key that pays each change the code on their own.
func TestEvalEstimate_PayerAndKeyEachChangeTheCode(t *testing.T) {
	for name, change := range map[string]func(s *server, settings *fakeEvalSettings){
		// On the platform's key only the payer differs.
		"payer alone": func(_ *server, settings *fakeEvalSettings) { settings.payer = payerCollective },
		"key alone":   func(s *server, _ *fakeEvalSettings) { s.llmDispatch = payerKeys(runnersKey, "") },
	} {
		t.Run(name, func(t *testing.T) {
			llm, _ := keyedModel(t, platformsKey)
			settings := &fakeEvalSettings{}
			s, _, jobs := estimateServer(llm, &fakeEvalCosts{price: dollarPrice()}, settings)
			s.llmDispatch = payerKeys("", "")
			est, _ := getEstimate(t, s, "tier=silver")
			change(s, settings)
			if rec := startRun(s, tierSilver, est.Code); rec.Code != http.StatusConflict ||
				!strings.Contains(rec.Body.String(), estimateChanged) || len(jobs.enqueued) != 0 {
				t.Errorf("HTTP %d: %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// A call with no answer is recorded as failed, so the run is no basis for the
// next estimate.
func TestEvalRunCalls_RecordsFailedCalls(t *testing.T) {
	for _, tier := range []string{tierBronze, tierSilver} {
		t.Run(tier, func(t *testing.T) {
			costs := &fakeEvalCosts{price: dollarPrice()}
			llm := evalModel(t, func(evalModelCall) bool { return true })
			s, _, jobs := estimateServer(llm, costs, &fakeEvalSettings{})
			s.llmDispatch = payerKeys("", "")
			startRun(s, tier, estimateCode(s, vUUID, "tier="+tier))
			if tier == tierSilver {
				runQueued(t, s, jobs)
			}
			if costs.failed == 0 {
				t.Errorf("recorded %d calls, %d failed", costs.calls, costs.failed)
			}
		})
	}
}

// A trigger case the judge fails without a usable reason still gets one.
func TestEvalTriggerCaseAlwaysGivesAReason(t *testing.T) {
	for reply, want := range map[string]string{
		`{"index":1}`: "the judge did not pick this skill, and gave no reason",
		"no idea":     "the judge's reply could not be read",
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw, _ := io.ReadAll(r.Body)
			text := reply
			if strings.Contains(string(raw), "near-miss") {
				text = `{"decoys":["a decoy skill"]}`
			}
			out, _ := json.Marshal(map[string]any{
				"type": "message", "model": failTestModel,
				"content": []map[string]string{{"type": "text", "text": text}},
				"usage":   map[string]int{"input_tokens": 1, "output_tokens": 1},
			})
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write(out)
		}))
		t.Cleanup(srv.Close)
		llm := &LLMClient{APIKey: platformsKey, Model: failTestModel, Endpoint: srv.URL, HTTP: srv.Client()}
		s, _, _ := estimateServer(llm, &fakeEvalCosts{}, &fakeEvalSettings{})
		harness := silverHarness(vCaller, "", "")
		trig, _ := s.runTriggerLeg(context.Background(), SilverEvalArgs{SkillID: vUUID}, ownerTestSkill().data, harness,
			s.resolveLLM(context.Background(), harness, "c-uuid", vCaller, ""), []evalCase{{ID: 1, Prompt: "say hello"}})
		if trig == nil || len(trig.Cases) != 1 || trig.Cases[0].Evidence != want {
			t.Errorf("%q: %+v", reply, trig)
		}
	}
}

// The last run an estimate is based on is one of the same tier.
func TestEvalEstimate_LastRunOfTheSameTier(t *testing.T) {
	llm, _ := keyedModel(t, platformsKey)
	costs := &fakeEvalCosts{price: dollarPrice()}
	s, _, _ := estimateServer(llm, costs, &fakeEvalSettings{})
	goldEstimateServer(s)
	for _, tier := range []string{tierBronze, tierSilver, tierGold} {
		if _, rec := getEstimate(t, s, "tier="+tier+"&target_id="+goldTargetID); rec.Code != http.StatusOK || costs.askedKind != tier {
			t.Errorf("%s: HTTP %d, asked for %q", tier, rec.Code, costs.askedKind)
		}
	}
}
