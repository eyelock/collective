// Agent-eval River worker (ADR-0177 §4/§5/§7). A run dispatches each fixture
// case through the REAL /v1/interact handler chain — a genuinely-verified
// member session token, the real registry ACL round-trip, real safeguards
// wrapping, real metering — then grades the single response with the shared
// checks/judge engine extracted from Silver (skill_silver.go).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// evalMemberTokenTTL bounds the minted member token to one run's lifetime —
// short-lived, minted fresh per run, never persisted.
const evalMemberTokenTTL = 10 * time.Minute

func (e riverEnqueuer) enqueueAgentEval(ctx context.Context, args AgentEvalArgs) error {
	_, err := e.client.Insert(ctx, args, nil)
	return err
}

// AgentEvalWorker drives one agent-eval run.
type AgentEvalWorker struct {
	river.WorkerDefaults[AgentEvalArgs]
	srv *server
}

// Timeout bounds a single run (one real dispatch + up to one judge call/case).
func (w *AgentEvalWorker) Timeout(*river.Job[AgentEvalArgs]) time.Duration {
	return 10 * time.Minute
}

// Work is River's entry point.
func (w *AgentEvalWorker) Work(ctx context.Context, job *river.Job[AgentEvalArgs]) error {
	return w.srv.runAgentEval(ctx, job.Args)
}

// runAgentEval executes a queued agent-eval run end to end. Terminal failures
// (a token mint failure, an unparseable stored suite) are recorded as
// status='error' and swallowed (return nil) so River does not retry a job that
// cannot succeed; transient infra errors return an error so River's bounded
// retry applies.
func (s *server) runAgentEval(ctx context.Context, args AgentEvalArgs) error {
	// The right to edit is checked again here: it may have gone since the run
	// was submitted (ADR-0177 §7).
	ar, err := s.agentEditors.ResolveEditor(ctx, args.CollectiveSlug, args.AgentID, args.CallerID)
	if errors.Is(err, errAgentNotFound) || (err == nil && !ar.Manages) {
		s.logger.Warn("agent-eval: run not started: the member who submitted it can no longer edit the agent",
			"run", args.RunID, "agent", args.AgentName)
		return s.failAgentEval(ctx, args)
	}
	if err != nil {
		return fmt.Errorf("check the runner may edit the agent: %w", err) // transient
	}

	_ = s.agentEvals.UpdateAgentEvalStatus(ctx, args.RunID, "running")

	doc, cerrs, verr := evals.ValidateEvals(args.EvalsJSON)
	if verr != nil || len(cerrs) > 0 {
		return s.failAgentEval(ctx, args)
	}
	runnable, skipped := evals.RunnableCases(doc)

	harness := registryAgent{
		Name:            "agent-eval-judge",
		OwnerPartner:    args.CallerID,
		SystemPrompt:    agentEvalHarnessPrompt,
		ResponseField:   "answer",
		PreferredVendor: args.TargetVendor,
		PreferredModel:  args.TargetModel,
	}
	resolved := s.resolveLLM(ctx, harness, args.CollectiveID, args.CallerID, "")

	ctx, err = s.pinAgentEvalSkills(ctx, args)
	if err != nil {
		return err // transient — let River retry
	}

	var rows []agentEvalCaseRow
	var reachabilityFailures int

	for _, c := range runnable {
		ir, status, err := s.dispatchAgentEvalCase(ctx, args, c.Prompt)
		if err != nil {
			return err // transient (token mint / handler wiring) — let River retry
		}
		row := agentEvalCaseRow{CaseID: c.ID, Prompt: c.Prompt}

		if status != http.StatusOK || ir.Status != "ok" {
			reachabilityFailures++
			reason := ir.Reason
			if reason == "" {
				reason = "dispatch did not return ok"
			}
			// Prefixed with the dispatch status so an ACL denial ("denied: no
			// policy match") reads distinctly from any other non-ok cause
			// ("error: …") — the gap-3 reachability guard (ADR-0177 §4) must
			// never look like an ordinary assertion/check failure OR blur
			// together with an unrelated invoke error.
			row.ReachabilityError = ir.Status + ": " + reason
			row.Results = caseResults{Summary: evals.CaseSummary{Total: 1, Failed: 1}}
			rows = append(rows, row)
			if err := s.agentEvals.InsertAgentEvalCase(ctx, args.RunID, row); err != nil {
				s.logger.Error("agent-eval: insert case failed", "run", args.RunID, "case", c.ID, "err", err)
			}
			continue
		}

		output := extractEvalText(ir.Result, orDefaultField(args.ResponseField))
		row.Output = firstN(output, 4000)
		checks := runAgentChecks(c.Checks, output, ir.Safeguards != nil)

		var asserts []evals.AssertionResult
		if len(c.Assertions) > 0 {
			reply, jResp, _ := s.runJudgeCall(ctx, args, harness, resolved, agentJudgePrompt(c, output))
			verdicts, judged := parseSingleJudge(reply)
			asserts = evals.AssertionResults(c.Assertions, verdicts, judged)
			_ = jResp
		}

		passes, total := evals.GradeCaseLeg(asserts, checks)
		row.Passes, row.Total = passes, total
		row.Results = caseResults{
			AssertionResults: asserts,
			CheckResults:     checks,
			Summary:          evals.CaseSummary{Passed: passes, Failed: total - passes, Total: total, PassRate: evals.Rate(passes, total)},
		}
		rows = append(rows, row)
		if err := s.agentEvals.InsertAgentEvalCase(ctx, args.RunID, row); err != nil {
			s.logger.Error("agent-eval: insert case failed", "run", args.RunID, "case", c.ID, "err", err)
		}
	}

	for _, c := range skipped {
		row := agentEvalCaseRow{CaseID: c.ID, Prompt: c.Prompt, Skipped: true}
		if err := s.agentEvals.InsertAgentEvalCase(ctx, args.RunID, row); err != nil {
			s.logger.Error("agent-eval: insert skipped case failed", "run", args.RunID, "case", c.ID, "err", err)
		}
	}

	bench := aggregateAgentBenchmark(rows, reachabilityFailures)
	grade := "passed"
	if reachabilityFailures > 0 || bench.Total == 0 || bench.Passes < bench.Total {
		grade = "failed"
	}
	benchJSON, _ := json.Marshal(bench)
	modelPinned := args.TargetVendor != "" || args.TargetModel != ""
	if err := s.agentEvals.CompleteAgentEvalRun(ctx, args.RunID, grade, resolved.Vendor, resolved.Model, args.ContentHash, modelPinned, benchJSON); err != nil {
		return err // transient — retry the finalise
	}
	s.logger.Info("agent-eval: run complete", "run", args.RunID, "agent", args.AgentName, "grade", grade,
		"pass_rate", bench.PassRate, "reachability_failures", reachabilityFailures)
	return nil
}

// pinAgentEvalSkills loads the agent's enabled skills once for the whole run and
// records their versions. Every case dispatched on the returned context runs
// those versions, even when another is made live meanwhile.
func (s *server) pinAgentEvalSkills(ctx context.Context, args AgentEvalArgs) (context.Context, error) {
	if args.PartnerRuntime || s.skillRuntime == nil {
		return ctx, nil
	}
	ctx = withEnabledSkillsMemo(ctx)
	skills, err := s.enabledSkills(ctx, args.AgentID)
	if err != nil {
		return ctx, fmt.Errorf("load enabled skills: %w", err)
	}
	versions := make([]agentEvalSkillVersion, 0, len(skills))
	for _, sk := range skills {
		versions = append(versions, agentEvalSkillVersion{SkillID: sk.ID, Name: sk.Name, VersionID: sk.VersionID, Seq: sk.VersionSeq})
	}
	if err := s.agentEvals.SetAgentEvalSkillVersions(ctx, args.RunID, versions); err != nil {
		return ctx, fmt.Errorf("record skill versions: %w", err)
	}
	return ctx, nil
}

// dispatchAgentEvalCase drives one case through the REAL /v1/interact handler
// chain (ADR-0177 §4): a genuinely-minted + genuinely-verified member session
// token for the designated eval-member Partner, the exact wrapped handler the
// live route uses (srv.interactHandler = authn.Middleware(handleInteract)), so
// ACL resolution is the registry's real network-crossing decision, not a
// bypass. Returns a transient error only for infra failures (token mint) that
// should retry; a denied/errored interaction is a NORMAL (non-error) result —
// it is graded as a reachability failure, not retried.
func (s *server) dispatchAgentEvalCase(ctx context.Context, args AgentEvalArgs, prompt string) (apitypes.InteractResponse, int, error) {
	token, err := s.signer.MintMemberToken(auth.MemberTokenClaims{
		PartnerID:      args.EvalMemberID,
		CollectiveID:   args.CollectiveID,
		CollectiveSlug: args.CollectiveSlug,
		Username:       "agent-eval-runner",
		Tier:           "associate",
	}, evalMemberTokenTTL)
	if err != nil {
		return apitypes.InteractResponse{}, 0, err
	}
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	reqBody, _ := json.Marshal(apitypes.InteractRequest{AgentID: args.AgentID, EngagementLevel: "assistant", Payload: payload})
	req := httptest.NewRequest(http.MethodPost, "/v1/interactions", bytes.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	if s.interactHandler == nil {
		// Not wired (should only happen in a misconfigured test double).
		return apitypes.InteractResponse{Status: "error", Reason: "interact dispatch not wired"}, http.StatusInternalServerError, nil
	}
	s.interactHandler.ServeHTTP(rec, req.WithContext(ctx))
	var ir apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &ir)
	return ir, rec.Code, nil
}

// runJudgeCall runs one grading prompt through the metered dispatch, billed as
// source='eval', eval_kind='agent', attributed to the agent under evaluation
// (ADR-0177 §8 — unlike the real-agent leg, which meters itself unchanged via
// the normal /v1/interact path).
func (s *server) runJudgeCall(ctx context.Context, args AgentEvalArgs, harness registryAgent, resolved *resolvedLLM, prompt string) (string, *LLMResponse, float64) {
	started := time.Now()
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	body, status, resp := invokeAgent(ctx, s.llm, s.logger, harness, payload, resolved, "")
	secs := time.Since(started).Seconds()
	if resp != nil {
		s.emitAgentEvalLLMUsage(ctx, args.CollectiveID, args.CallerID, args.AgentID, resp)
	}
	if status != "ok" {
		return "", resp, secs
	}
	return extractEvalText(body, "answer"), resp, secs
}

// emitAgentEvalLLMUsage writes one source=eval, eval_kind=agent llm.usage
// event, attributed to the agent under evaluation (ADR-0177 §8).
func (s *server) emitAgentEvalLLMUsage(ctx context.Context, collectiveID, callerID, agentID string, resp *LLMResponse) {
	id := uuid.New().String()
	payload := map[string]any{
		"outbox_id":          id,
		"collective_id":      collectiveID,
		"source":             "eval",
		"vendor":             resp.Vendor,
		"model":              resp.Model,
		"key_source":         resp.KeySource,
		"input_tokens":       resp.Tokens.Input,
		"cache_write_tokens": resp.Tokens.CacheWrite,
		"cache_read_tokens":  resp.Tokens.CacheRead,
		"output_tokens":      resp.Tokens.Output,
		"caller_partner":     callerID,
		"agent_id":           agentID,
		"occurred_at":        time.Now().UTC().Format(time.RFC3339Nano),
		"eval_kind":          "agent",
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return
	}
	if err := s.outbox.InsertOutbox(ctx, id, collectiveID, "llm.usage", b); err != nil {
		s.logger.Error("agent-eval llm.usage emit failed", "err", err)
	}
}

// failAgentEval records an unrecoverable run as errored. Returns nil so River
// does not retry a job that cannot succeed.
func (s *server) failAgentEval(ctx context.Context, args AgentEvalArgs) error {
	if err := s.agentEvals.CompleteAgentEvalRun(ctx, args.RunID, "error", "", "", args.ContentHash, false, json.RawMessage(`{}`)); err != nil {
		s.logger.Error("agent-eval: mark errored failed", "run", args.RunID, "err", err)
	}
	return nil
}

// aggregateAgentBenchmark rolls per-case pass counts into the run summary.
func aggregateAgentBenchmark(cases []agentEvalCaseRow, reachabilityFailures int) agentEvalBenchmark {
	var passes, total, casesRun int
	for _, c := range cases {
		if c.Skipped {
			continue
		}
		casesRun++
		passes += c.Passes
		total += c.Total
	}
	return agentEvalBenchmark{
		CasesRun:             casesRun,
		Passes:               passes,
		Total:                total,
		PassRate:             evals.Rate(passes, total),
		ReachabilityFailures: reachabilityFailures,
	}
}

// agentEvalErrorHandler flips a run's row to status='error' when River
// finally discards it (exhausts retries on a permanently-failing job) —
// without this, a run stuck on a transient error is left status='running'
// forever with no reaper to notice. Wired as the SHARED river.Config
// ErrorHandler in main.go (one River client, one config, all worker kinds),
// so it type-switches on job.Kind and is a no-op for every other job kind
// (Silver/Security/Gold keep today's behaviour unchanged).
type agentEvalErrorHandler struct{ srv *server }

// HandleError marks the run errored only on the job's LAST attempt (the one
// about to be discarded, never retried) — an in-progress retry must not be
// stomped to 'error' while it can still succeed.
func (h agentEvalErrorHandler) HandleError(ctx context.Context, job *rivertype.JobRow, err error) *river.ErrorHandlerResult {
	if job.Kind != (AgentEvalArgs{}).Kind() || job.Attempt < job.MaxAttempts {
		return nil
	}
	h.markRunErrored(ctx, job)
	return nil
}

// HandlePanic applies the same last-attempt rule as HandleError.
func (h agentEvalErrorHandler) HandlePanic(ctx context.Context, job *rivertype.JobRow, panicVal any, trace string) *river.ErrorHandlerResult {
	if job.Kind != (AgentEvalArgs{}).Kind() || job.Attempt < job.MaxAttempts {
		return nil
	}
	h.markRunErrored(ctx, job)
	return nil
}

func (h agentEvalErrorHandler) markRunErrored(ctx context.Context, job *rivertype.JobRow) {
	var args AgentEvalArgs
	if err := json.Unmarshal(job.EncodedArgs, &args); err != nil || args.RunID == "" {
		return
	}
	if err := h.srv.agentEvals.CompleteAgentEvalRun(ctx, args.RunID, "error", "", "", args.ContentHash, false, json.RawMessage(`{}`)); err != nil {
		h.srv.logger.Error("agent-eval: mark errored on final retry failed", "run", args.RunID, "err", err)
	}
}

// orDefaultField defaults an empty response_field to "answer" (invokeAgent's
// own default), so the extractor looks at the same key invokeAgent wrote.
func orDefaultField(field string) string {
	if field == "" {
		return "answer"
	}
	return field
}
