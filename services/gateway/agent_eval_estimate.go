// The cost of an agent eval run (ADR-0177 §8): the estimate a member sees before
// starting one, and the actual cost after it. It uses the estimate step of
// eval_cost.go, priced in two parts: the agent's answers and their grading,
// which may run on different models and keys.
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"regexp"
	"slices"
	"strings"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// costNotKnown is the price status of answers from a Partner's own runtime,
// whose spend the gateway can't price.
const costNotKnown = "not_known"

// vendorPartnerRuntime is the vendor of a usage record from a Partner's own
// runtime.
const vendorPartnerRuntime = "partner-runtime"

// agentEstimatePart is one part of a run's estimate.
type agentEstimatePart struct {
	// Model is null for answers from a Partner's own runtime.
	Model       *pricedModel `json:"model"`
	KeySource   string       `json:"key_source"`
	AmountUSD   *float64     `json:"amount_usd"`
	PriceStatus string       `json:"price_status"` // estimated | no_price_set | not_known
}

// agentEvalEstimate is what a member sees before an agent run.
type agentEvalEstimate struct {
	// AmountUSD is the answers and the grading together; null unless both parts
	// have an amount.
	AmountUSD   *float64          `json:"amount_usd"`
	PriceStatus string            `json:"price_status"`
	Answers     agentEstimatePart `json:"answers"`
	// Grading is null when no case has assertions, so no model grades the run.
	Grading *agentEstimatePart `json:"grading"`
	Payer   string             `json:"payer"`
	Basis   string             `json:"basis"` // length | last_run
	Cases   int                `json:"cases"`
	// Code goes back on the run request as estimate_code.
	Code string `json:"estimate_code"`
}

// agentEvalModels are the resolved models of a run: answer is nil on a Partner's
// own runtime, judge when no case has assertions.
type agentEvalModels struct {
	answer, judge *resolvedLLM
}

// agentEvalModels resolves what a run would call, on the keys payer allows.
func (s *server) agentEvalModels(ctx context.Context, sc agentEvalScope, payer, judgeVendor, judgeModel string, runnable []evalCase) agentEvalModels {
	var m agentEvalModels
	keyHolder := evalKeyHolder(payer, sc.CallerID)
	if sc.Agent.RuntimeURL == "" {
		m.answer = s.resolveLLM(ctx, sc.Agent, sc.CollectiveID, keyHolder, "")
	}
	if slices.ContainsFunc(runnable, func(c evalCase) bool { return len(c.Assertions) > 0 }) {
		m.judge = s.resolveLLM(ctx, agentJudgeHarness(sc.CallerID, judgeVendor, judgeModel), sc.CollectiveID, keyHolder, "")
	}
	return m
}

// agentEvalKeyRefusal says why a run can't start for want of a key, or "".
func (s *server) agentEvalKeyRefusal(m agentEvalModels, payer string) string {
	for _, r := range []*resolvedLLM{m.answer, m.judge} {
		if r == nil {
			continue
		}
		if why := s.evalKeyRefusal(r, payer); why != "" {
			return why
		}
	}
	return ""
}

// lastAgentRun is the usage ledger of an agent's last run whose calls all
// answered.
type lastAgentRun struct {
	Calls []lastAgentCall
}

// lastAgentCall is one model call of that run.
type lastAgentCall struct {
	// InteractionID names the ask an answer's call belongs to; empty on a
	// grading call.
	InteractionID string
	Model         pricedModel
	Tokens        evalTokens
}

// perCase is the tokens a case took last time, to answer and to grade. ok is
// false when the run didn't use these models, so its tokens say nothing about
// this one. A nil model is a part that isn't estimated.
func (l lastAgentRun) perCase(answer, judge *pricedModel) (answers, grading evalTokens, ok bool) {
	asks := map[string]bool{}
	graded := 0
	for _, c := range l.Calls {
		want, sum := answer, &answers
		if c.InteractionID == "" {
			want, sum = judge, &grading
			graded++
		} else {
			asks[c.InteractionID] = true
		}
		if want == nil {
			continue
		}
		if !sameModel(c.Model, *want) {
			return evalTokens{}, evalTokens{}, false
		}
		sum.add(c.Tokens)
	}
	if (answer != nil && len(asks) == 0) || (judge != nil && graded == 0) {
		return evalTokens{}, evalTokens{}, false
	}
	return answers.times(1 / float64(max(len(asks), 1))), grading.times(1 / float64(max(graded, 1))), true
}

// datedSuffix is how a vendor names a snapshot of a model.
var datedSuffix = regexp.MustCompile(`^-([0-9]{8}|[0-9]{4}-[0-9]{2}-[0-9]{2})$`)

// sameModel reports whether got, as a vendor echoed it, is the model asked for.
func sameModel(got, asked pricedModel) bool {
	rest, found := strings.CutPrefix(got.Model, asked.Model)
	return got.Vendor == asked.Vendor && found && (rest == "" || datedSuffix.MatchString(rest))
}

func (t *evalTokens) add(o evalTokens) {
	t.Input += o.Input
	t.CacheWrite += o.CacheWrite
	t.CacheRead += o.CacheRead
	t.Output += o.Output
}

func (t evalTokens) times(n float64) evalTokens {
	return evalTokens{Input: t.Input * n, CacheWrite: t.CacheWrite * n, CacheRead: t.CacheRead * n, Output: t.Output * n}
}

// agentEstimateInput is everything an agent run's estimate is made from.
type agentEstimateInput struct {
	scope    agentEvalScope
	doc      evals.EvalsDoc
	runnable []evalCase
	payer    string
	models   agentEvalModels
}

// estimateAgentRun prices an agent run. It is not a limit: an agent with tools
// may call its model more than once a case.
func (s *server) estimateAgentRun(ctx context.Context, in agentEstimateInput) (agentEvalEstimate, error) {
	est := agentEvalEstimate{Payer: in.payer, Basis: basisLength, Cases: len(in.runnable)}
	est.Answers = agentEstimatePart{KeySource: keySourcePartner, PriceStatus: costNotKnown}
	var answerModel, judgeModel *pricedModel
	if r := in.models.answer; r != nil {
		answerModel = &pricedModel{Vendor: r.Vendor, Model: r.Model}
		est.Answers = agentEstimatePart{Model: answerModel, KeySource: r.KeySource}
	}
	if r := in.models.judge; r != nil {
		judgeModel = &pricedModel{Vendor: r.Vendor, Model: r.Model}
		est.Grading = &agentEstimatePart{Model: judgeModel, KeySource: r.KeySource}
	}
	// Made before any amount is set: the suite, the payer, the models and the
	// keys that pay.
	est.Code = evalEstimateCode(in.scope.AgentID, "agent", in.doc, in.payer, est.Answers, est.Grading)

	last, err := s.agentEvals.LastAgentEvalRun(ctx, in.scope.AgentID, in.scope.CollectiveID)
	if err != nil {
		return est, err
	}
	var answers, grading evalTokens
	perAnswer, perGrade, found := last.perCase(answerModel, judgeModel)
	judged := 0
	for _, c := range in.runnable {
		if len(c.Assertions) > 0 {
			judged++
		}
	}
	if found && len(last.Calls) > 0 {
		answers, grading = perAnswer.times(float64(len(in.runnable))), perGrade.times(float64(judged))
		est.Basis = basisLastRun
	} else {
		answers, grading = s.agentTokensFromLength(ctx, in)
	}

	if answerModel != nil {
		if est.Answers.AmountUSD, est.Answers.PriceStatus, err = s.estimateAmount(ctx, *answerModel, answers); err != nil {
			return est, err
		}
	}
	if est.Grading != nil {
		if est.Grading.AmountUSD, est.Grading.PriceStatus, err = s.estimateAmount(ctx, *judgeModel, grading); err != nil {
			return est, err
		}
	}
	est.AmountUSD, est.PriceStatus = totalOf(est.Answers, est.Grading)
	return est, nil
}

// totalOf adds the parts, or says why there is no total: a missing part is never
// counted as nothing.
func totalOf(answers agentEstimatePart, grading *agentEstimatePart) (*float64, string) {
	if answers.PriceStatus == costNotKnown {
		return nil, costNotKnown
	}
	if answers.AmountUSD == nil || (grading != nil && grading.AmountUSD == nil) {
		return nil, costNoPriceSet
	}
	total := *answers.AmountUSD
	if grading != nil {
		total += *grading.AmountUSD
	}
	return &total, costEstimated
}

// agentTokensFromLength counts each call a run makes: its input from the length
// of what is sent, its output as the full allowance.
func (s *server) agentTokensFromLength(ctx context.Context, in agentEstimateInput) (answers, grading evalTokens) {
	agent := in.scope.Agent
	var skills string
	if in.models.answer != nil {
		skills = s.composeSkillsContext(ctx, agent.ID, in.scope.CollectiveSlug)
	}
	judge := agentJudgeHarness(in.scope.CallerID, "", "")
	for _, c := range in.runnable {
		answers.add(evalTokens{Input: tokensForText(agentIdentityPreamble(agent), agent.SystemPrompt, skills, c.Prompt), Output: defaultMaxTokens})
		if len(c.Assertions) > 0 {
			// The judge also reads the answer.
			in := tokensForText(agentIdentityPreamble(judge), judge.SystemPrompt, agentJudgePrompt(c, ""))
			grading.add(evalTokens{Input: in + defaultMaxTokens, Output: defaultMaxTokens})
		}
	}
	return answers, grading
}

// runnableStoredSuite reads the agent's stored suite, or says why it can't be
// run. It writes the response on a refusal and reports false.
func (s *server) runnableStoredSuite(w http.ResponseWriter, r *http.Request, sc agentEvalScope) (evals.EvalsDoc, []evalCase, int, bool) {
	fail := func(status int, why string) (evals.EvalsDoc, []evalCase, int, bool) {
		httpx.RespondJSON(w, status, map[string]string{"error": why})
		return evals.EvalsDoc{}, nil, 0, false
	}
	suite, found, err := s.agentEvals.GetAgentEvalSuite(r.Context(), sc.AgentID, sc.CollectiveID)
	if err != nil {
		return fail(http.StatusInternalServerError, "could not load evals")
	}
	if !found {
		return fail(http.StatusBadRequest, "no eval suite is saved for this agent (save one with PUT /v1/agents/{id}/evals)")
	}
	doc, cerrs, err := evals.ValidateEvals(json.RawMessage(suite.Evals))
	if err != nil || len(cerrs) > 0 {
		return fail(http.StatusBadRequest, "the saved eval suite is not valid; save it again")
	}
	runnable, _ := evals.RunnableCases(doc)
	if len(runnable) == 0 {
		return fail(http.StatusBadRequest, "no runnable cases (cases with input files are not supported yet)")
	}
	return doc, runnable, suite.Revision, true
}

const agentEstimateRequired = "The run didn't start: it has no estimate_code. Get one from GET /v1/agents/{id}/evals/estimate and send it with the run."

// refuseStaleAgentEstimate stops a start without the code of the estimate the
// member saw (428), with one that no longer matches what would run (409, with
// the new estimate), or with a maximum cost the estimate doesn't pass (409, with
// the estimate). true means the response has been written.
func (s *server) refuseStaleAgentEstimate(w http.ResponseWriter, r *http.Request, sent runStart, in agentEstimateInput) bool {
	if sent.MaxCost.invalid {
		httpx.RespondJSON(w, http.StatusBadRequest, map[string]string{"error": maxCostInvalid})
		return true
	}
	if sent.EstimateCode == "" {
		httpx.RespondJSON(w, http.StatusPreconditionRequired, map[string]string{"error": agentEstimateRequired})
		return true
	}
	est, err := s.estimateAgentRun(r.Context(), in)
	if err != nil {
		s.logger.Error("agent-eval estimate failed", "err", err, "agent", in.scope.AgentID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not estimate the cost of this run"})
		return true
	}
	why := estimateChanged
	if est.Code == sent.EstimateCode {
		if why = sent.MaxCost.over(est.AmountUSD, est.unknownCost()...); why == "" {
			return false
		}
	}
	httpx.RespondJSON(w, http.StatusConflict, map[string]any{"error": why, "estimate": est})
	return true
}

// unknownCost says why each part of an estimate has no amount.
func (e agentEvalEstimate) unknownCost() []string {
	var why []string
	for _, p := range []*agentEstimatePart{&e.Answers, e.Grading} {
		switch {
		case p == nil || p.AmountUSD != nil:
		case p.PriceStatus == costNotKnown:
			why = append(why, unknownRuntimeCost)
		case p.Model != nil:
			why = append(why, noPriceCost+p.Model.Model)
		}
	}
	return slices.Compact(why)
}

// handleAgentEvalEstimate shows what a run would cost and who would pay, without
// starting it.
//
// GET /v1/agents/{id}/evals/estimate?target_vendor=&target_model= (the judge's)
func (s *server) handleAgentEvalEstimate(w http.ResponseWriter, r *http.Request) {
	sc, ok := s.requireAgentEditor(w, r)
	if !ok {
		return
	}
	doc, runnable, _, ok := s.runnableStoredSuite(w, r, sc)
	if !ok {
		return
	}
	payer, err := s.evalPayer(r.Context(), sc.CollectiveID)
	if err != nil {
		s.logger.Error("eval settings read failed", "err", err)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not check who pays for this run"})
		return
	}
	q := r.URL.Query()
	models := s.agentEvalModels(r.Context(), sc, payer, q.Get("target_vendor"), q.Get("target_model"), runnable)
	if why := s.agentEvalKeyRefusal(models, payer); why != "" {
		httpx.RespondJSON(w, http.StatusConflict, map[string]string{"error": why})
		return
	}
	est, err := s.estimateAgentRun(r.Context(), agentEstimateInput{scope: sc, doc: doc, runnable: runnable, payer: payer, models: models})
	if err != nil {
		s.logger.Error("agent-eval estimate failed", "err", err, "agent", sc.AgentID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not estimate the cost of this run"})
		return
	}
	httpx.RespondJSON(w, http.StatusOK, est)
}

// agentRunCost is what a run actually cost.
type agentRunCost struct {
	Status    string   `json:"status"` // final | pending | no_price_set | not_known | not_recorded
	ActualUSD *float64 `json:"actual_usd"`
	// GradingUSD is what grading cost when the answers' cost is not known.
	GradingUSD *float64 `json:"grading_usd,omitempty"`
}

// agentRunUsage is what the ledger holds for one run.
type agentRunUsage struct {
	// Calls is what the run recorded it made; nil for a run from before that.
	Calls *int
	// PartnerRuntime: the run's answers came from a Partner's own runtime.
	PartnerRuntime bool
	// Rows is every ledger row of the run; Runtime those from a Partner's own
	// runtime, which carry no price.
	Rows, Runtime, Unpriced int
	// Sum is the cost of the rows that are not the runtime's.
	Sum float64
}

// agentRunCostOf turns a run's ledger rows into what it cost.
func agentRunCostOf(status string, u agentRunUsage) agentRunCost {
	if !evals.IsTerminal(status) {
		return agentRunCost{Status: costPending}
	}
	c := runCostOf(u.Calls, u.Rows, u.Unpriced, u.Sum)
	out := agentRunCost{Status: c.Status, ActualUSD: c.ActualUSD}
	// A runtime call that got no answer leaves no row, and may still have spent,
	// so the run says it rather than the rows. A runtime row covers an agent
	// moved to a runtime while its run was going.
	if (!u.PartnerRuntime && u.Runtime == 0) || (c.Status != costFinal && c.Status != costNoPriceSet) {
		return out
	}
	out = agentRunCost{Status: costNotKnown}
	if c.Status == costFinal && u.Rows > u.Runtime {
		out.GradingUSD = c.ActualUSD
	}
	return out
}

// agentRunCosts is the actual cost of each run; empty when it can't be read, so
// a run still shows without it.
func (s *server) agentRunCosts(ctx context.Context, collectiveID string, statuses map[string]string) map[string]*agentRunCost {
	if len(statuses) == 0 {
		return nil
	}
	ids := make([]string, 0, len(statuses))
	for id := range statuses {
		ids = append(ids, id)
	}
	usage, err := s.agentEvals.AgentEvalRunUsage(ctx, collectiveID, ids)
	if err != nil {
		s.logger.Error("agent-eval: read run costs failed", "err", err)
		return nil
	}
	out := map[string]*agentRunCost{}
	for id, u := range usage {
		c := agentRunCostOf(statuses[id], u)
		out[id] = &c
	}
	return out
}
