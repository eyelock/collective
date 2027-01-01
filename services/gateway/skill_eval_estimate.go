// The estimate for a skill run a member starts: Bronze, Silver, or a Gold check
// run by hand. The start of a run builds the same estimate to check the code the
// member sends back.
package main

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"

	"github.com/eyelock/collective/libs/httpx"
	"github.com/eyelock/collective/services/gateway/internal/authctx"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

const (
	tierBronze = "bronze"
	tierSilver = "silver"
	tierGold   = "gold"
)

// skillEvalEstimate is what a member sees before a skill run.
type skillEvalEstimate struct {
	Tier string `json:"tier"`
	// AmountUSD covers the answers and the grading; null when the model has no
	// price.
	AmountUSD   *float64    `json:"amount_usd"`
	PriceStatus string      `json:"price_status"` // estimated | no_price_set
	AnswerModel pricedModel `json:"answer_model"`
	// GradingModel is null for Bronze, which calls no model to grade.
	GradingModel *pricedModel `json:"grading_model"`
	// Payer is who is billed; KeySource is whose key pays the vendor.
	Payer     string `json:"payer"`
	KeySource string `json:"key_source"`
	Basis     string `json:"basis"` // length | last_run
	Cases     int    `json:"cases"`
	// Code goes back on the run request as estimate_code.
	Code string `json:"estimate_code"`
}

// skillEstimateInput is everything a skill run's estimate is made from.
type skillEstimateInput struct {
	tier           string
	skill          evalSkillData
	collectiveID   string
	collectiveSlug string
	doc            evals.EvalsDoc // Silver and Gold
	payer          string
	resolved       *resolvedLLM
}

// estimateSkillRun prices a skill run. A Silver run grades on the model that
// answers, so both model names are that one.
func (s *server) estimateSkillRun(ctx context.Context, in skillEstimateInput) (skillEvalEstimate, error) {
	model := pricedModel{Vendor: in.resolved.Vendor, Model: in.resolved.Model}
	est := skillEvalEstimate{
		Tier: in.tier, AnswerModel: model, Payer: in.payer, KeySource: in.resolved.KeySource,
		Basis: basisLength, Cases: 1,
	}
	var suite any = smokePrompt(in.skill.Frontmatter)
	if in.tier != tierBronze {
		runnable, _ := evals.RunnableCases(in.doc)
		est.Cases = len(runnable)
		est.GradingModel = &model
		suite = in.doc
	}
	est.Code = evalEstimateCode(in.skill.ID, in.tier, suite, model, in.payer, in.resolved.KeySource)

	var tokens evalTokens
	var last evalTokens
	found := false
	if s.evalCosts != nil {
		var err error
		last, found, err = s.evalCosts.LastRunTokens(ctx, in.collectiveID, in.skill.ID, in.tier, model)
		if err != nil {
			return est, err
		}
	}
	if found {
		n := float64(est.Cases)
		tokens = evalTokens{Input: last.Input * n, CacheWrite: last.CacheWrite * n, CacheRead: last.CacheRead * n, Output: last.Output * n}
		est.Basis = basisLastRun
	} else {
		tokens = s.tokensFromLength(ctx, in)
	}

	var err error
	est.AmountUSD, est.PriceStatus, err = s.estimateAmount(ctx, model, tokens)
	return est, err
}

// tokensFromLength counts each call a run makes (skill_silver_worker.go): its
// input from the length of what is sent, its output as the full allowance.
func (s *server) tokensFromLength(ctx context.Context, in skillEstimateInput) evalTokens {
	var t evalTokens
	call := func(parts ...string) {
		t.Input += tokensForText(parts...)
		t.Output += defaultMaxTokens
	}
	skills := composeOneSovereignSkill(ctx, in.skill, in.collectiveSlug, s.nativeCap)
	if in.tier == tierBronze {
		call(evalHarnessPrompt, skills, smokePrompt(in.skill.Frontmatter))
		return t
	}

	runnable, _ := evals.RunnableCases(in.doc)
	for _, c := range runnable {
		call(evalHarnessPrompt, skills, c.Prompt)
		call(evalHarnessPrompt, c.Prompt)
		if len(c.Assertions) > 0 {
			call(evalHarnessPrompt, evals.JudgePrompt(c, "", ""))
			// The judge reads both answers.
			t.Input += 2 * defaultMaxTokens
		}
	}

	var fm struct {
		Description string `json:"description"`
	}
	_ = jsonUnmarshal(in.skill.Frontmatter, &fm)
	if fm.Description == "" {
		return t
	}
	call(evalHarnessPrompt, syntheticDecoyPrompt(in.skill.Name, fm.Description))
	// The decoys aren't written yet: three, each about as long as this one.
	decoys := []string{fm.Description, fm.Description, fm.Description}
	for _, c := range in.doc.Evals {
		if c.Prompt != "" {
			call(evalHarnessPrompt, triggerJudgePrompt(fm.Description, decoys, c.Prompt))
		}
	}
	return t
}

// handleEvalEstimate shows what a run would cost and who would pay, without
// starting it.
//
//	@Summary      Estimate an eval run
//	@Description  The cost, models and payer of a run, and the code to send back when starting it. tier is bronze, silver or gold; target_vendor and target_model pin a silver run's model; target_id names a gold target.
//	@Tags         skills
//	@Produce      json
//	@Security     BearerAuth
//	@Param        id             path   string  true   "skill id"
//	@Param        tier           query  string  true   "bronze, silver or gold"
//	@Param        target_vendor  query  string  false  "silver only"
//	@Param        target_model   query  string  false  "silver only"
//	@Param        target_id      query  string  false  "gold only"
//	@Success      200  {object}  skillEvalEstimate
//	@Router       /v1/skills/{id}/evals/estimate [get]
func (s *server) handleEvalEstimate(w http.ResponseWriter, r *http.Request) {
	fail := func(status int, why string) {
		httpx.RespondJSON(w, status, map[string]string{"error": why})
	}
	callerID := authctx.PartnerID(r.Context())
	if callerID == "" {
		fail(http.StatusInternalServerError, "no caller identity")
		return
	}
	collectiveID := s.callerCollectiveUUID(r.Context(), w)
	if collectiveID == "" {
		return
	}
	skillID := r.PathValue("id")
	if _, err := uuid.Parse(skillID); err != nil {
		fail(http.StatusBadRequest, "invalid skill id")
		return
	}
	q := r.URL.Query()
	tier := q.Get("tier")
	if tier != tierBronze && tier != tierSilver && tier != tierGold {
		fail(http.StatusBadRequest, `tier is required: "bronze", "silver" or "gold"`)
		return
	}
	// The same right as starting the run.
	if _, ok := s.requireSkillAccess(w, r, skillID, collectiveID, skillWriteAccess); !ok {
		return
	}

	in := skillEstimateInput{tier: tier, collectiveID: collectiveID, collectiveSlug: authctx.CollectiveSlug(r.Context())}
	var vendor, pinned string
	var sk evalSkillData
	var ok bool
	switch tier {
	case tierGold:
		targetID := q.Get("target_id")
		if _, err := uuid.Parse(targetID); err != nil {
			fail(http.StatusBadRequest, "target_id is required for gold, as the id of a target")
			return
		}
		t, found, err := s.gold.GetTarget(r.Context(), skillID, collectiveID, targetID)
		if err != nil {
			fail(http.StatusInternalServerError, "could not load target")
			return
		}
		if !found {
			fail(http.StatusNotFound, "no such target")
			return
		}
		vendor, pinned = t.Vendor, t.Model
		// Gold runs what agents run: the live version.
		sk, ok = s.evalLoader.loadSkillVersion(r.Context(), skillID, collectiveID, "")
	case tierSilver:
		vendor, pinned = q.Get("target_vendor"), q.Get("target_model")
		sk, ok = s.evalLoader.loadSkillForEval(r.Context(), skillID, collectiveID)
	default:
		sk, ok = s.evalLoader.loadSkillForEval(r.Context(), skillID, collectiveID)
	}
	if !ok {
		fail(http.StatusNotFound, "skill not found in this collective")
		return
	}
	in.skill = sk

	if tier != tierBronze {
		raw := sk.Evals
		if tier == tierSilver {
			// The working copy, as a Silver start reads it.
			stored, found, err := s.silver.GetEvalsJSON(r.Context(), skillID, collectiveID)
			if err != nil || !found {
				fail(http.StatusInternalServerError, "could not load evals")
				return
			}
			raw = stored
		}
		doc, why := runnableSuite(raw)
		if why != "" {
			fail(http.StatusBadRequest, why)
			return
		}
		in.doc = doc
	}

	payer, err := s.evalPayer(r.Context(), collectiveID)
	if err != nil {
		s.logger.Error("eval settings read failed", "err", err)
		fail(http.StatusInternalServerError, "could not check who pays for this run")
		return
	}
	in.payer = payer
	in.resolved = s.resolveLLM(r.Context(), silverHarness(callerID, vendor, pinned), collectiveID, evalKeyHolder(payer, callerID), "")
	if why := s.evalKeyRefusal(in.resolved, payer); why != "" {
		fail(http.StatusConflict, why)
		return
	}

	est, err := s.estimateSkillRun(r.Context(), in)
	if err != nil {
		s.logger.Error("eval estimate failed", "err", err, "skill", skillID)
		fail(http.StatusInternalServerError, "could not estimate the cost of this run")
		return
	}
	httpx.RespondJSON(w, http.StatusOK, est)
}

// runnableSuite reads a stored suite, or says why it can't be run.
func runnableSuite(raw json.RawMessage) (evals.EvalsDoc, string) {
	if len(raw) == 0 {
		return evals.EvalsDoc{}, "this skill has no evals yet — author some before running Silver"
	}
	doc, cerrs, err := evals.ValidateEvals(raw)
	if err != nil || len(cerrs) > 0 {
		return doc, "stored evals are invalid — re-save them"
	}
	if runnable, _ := evals.RunnableCases(doc); len(runnable) == 0 {
		return doc, "no runnable cases (cases with input files are not supported yet)"
	}
	return doc, ""
}

// estimateChanged is the answer to a start whose code no longer matches.
const estimateChanged = "The run didn't start. The suite, a model or who pays has changed since the estimate. Check the new estimate and run again."

// estimateRequired is the answer to a start that sends no code.
const estimateRequired = "The run didn't start: it has no estimate_code. Get one from GET /v1/skills/{id}/evals/estimate and send it with the run."

// refuseStaleEstimate stops a start a member makes without the code of the
// estimate they saw (428), with one that no longer matches what would run (409,
// with the new estimate), or with a maximum cost the estimate doesn't pass (409,
// with the estimate). true means the response has been written.
// Scheduled Gold runs and routing sweeps have no member and never come here.
func (s *server) refuseStaleEstimate(w http.ResponseWriter, r *http.Request, sent runStart, in skillEstimateInput) bool {
	// "status" and "detail" are what a Bronze answer says it with.
	refuse := func(status int, why string, est *skillEvalEstimate) bool {
		body := map[string]any{"error": why, "status": "error", "detail": why}
		if est != nil {
			body["estimate"] = est
		}
		httpx.RespondJSON(w, status, body)
		return true
	}
	if sent.MaxCost.invalid {
		return refuse(http.StatusBadRequest, maxCostInvalid, nil)
	}
	if sent.EstimateCode == "" {
		return refuse(http.StatusPreconditionRequired, estimateRequired, nil)
	}
	est, err := s.estimateSkillRun(r.Context(), in)
	if err != nil {
		s.logger.Error("eval estimate failed", "err", err, "skill", in.skill.ID)
		httpx.RespondJSON(w, http.StatusInternalServerError, map[string]string{"error": "could not estimate the cost of this run"})
		return true
	}
	if est.Code != sent.EstimateCode {
		return refuse(http.StatusConflict, estimateChanged, &est)
	}
	if why := sent.MaxCost.over(est.AmountUSD, noPriceCost+est.AnswerModel.Model); why != "" {
		return refuse(http.StatusConflict, why, &est)
	}
	return false
}

// addRunCalls records the calls a run made, so its cost is complete only once
// the ledger has them all. Best-effort: a miss leaves the cost unstated.
func (s *server) addRunCalls(ctx context.Context, runID string, calls, failed int) {
	if s.evalCosts == nil || runID == "" {
		return
	}
	if err := s.evalCosts.AddRunCalls(ctx, runID, calls, failed); err != nil {
		s.logger.Error("eval: record run calls failed", "err", err, "run", runID)
	}
}

// runCosts is the actual cost of each run; empty when it can't be read, so a
// run still shows without it.
func (s *server) runCosts(ctx context.Context, collectiveID string, runIDs []string) map[string]evalRunCost {
	if s.evalCosts == nil || len(runIDs) == 0 {
		return nil
	}
	costs, err := s.evalCosts.RunCosts(ctx, collectiveID, runIDs)
	if err != nil {
		s.logger.Error("eval: read run costs failed", "err", err)
		return nil
	}
	return costs
}
