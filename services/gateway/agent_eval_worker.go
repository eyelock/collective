// Agent-eval River worker (ADR-0177 §4/§5/§7). A run dispatches each case
// through the REAL /v1/interact handler chain, as the runner and marked as a
// test — a genuinely-verified session token, a real registry read, real safeguards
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
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/riverqueue/river"
	"github.com/riverqueue/river/rivertype"

	"github.com/eyelock/collective/libs/auth"
	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// runnerTokenTTL bounds the runner's session token to one run's lifetime —
// minted fresh for each dispatch, never persisted.
const runnerTokenTTL = 10 * time.Minute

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

// Why a run ended in "error". Stored on the run and returned with it.
const (
	reasonRunNotQueued    = "the run could not be queued"
	reasonRunnerNotEditor = "the member who started this run can no longer edit the agent"
	reasonRunAgentGone    = "the agent no longer exists"
	reasonRunSuiteInvalid = "the suite this run was queued with is not valid"
	reasonRunSkillsMoved  = "the agent's skills changed between two attempts of this run; start a new run"
	reasonRunAttempts     = "the run did not finish in 3 attempts; the cases it finished are kept"
	reasonRunAgentMoved   = "the agent's prompt or model changed during the run; start a new run"
)

// errAgentEvalSkillsMoved stops a retry from grading two sets of skills as one.
var errAgentEvalSkillsMoved = errors.New("agent skills changed between attempts")

// runAgentEval executes a queued agent-eval run end to end. A run that cannot
// succeed is recorded as status='error' with its reason and returns nil, so River
// does not retry it; a transient infra error is returned, so River tries again.
// Another attempt keeps the cases earlier ones finished: no answer is paid for
// twice (ADR-0177 §7).
func (s *server) runAgentEval(ctx context.Context, args AgentEvalArgs) error {
	// The right to edit is checked again here: it may have gone since the run
	// was submitted (ADR-0177 §7).
	ar, err := s.agentEditors.ResolveEditor(ctx, args.CollectiveSlug, args.AgentID, args.CallerID)
	switch {
	case errors.Is(err, errAgentNotFound):
		return s.failAgentEval(ctx, args, reasonRunAgentGone)
	case err != nil:
		return fmt.Errorf("check the runner may edit the agent: %w", err) // transient
	case !ar.Manages:
		return s.failAgentEval(ctx, args, reasonRunnerNotEditor)
	}

	run, found, err := s.agentEvals.GetAgentEvalRun(ctx, args.RunID, args.AgentID, args.CollectiveID)
	if err != nil {
		return fmt.Errorf("read the run: %w", err)
	}
	if !found || evals.IsTerminal(run.Status) {
		return nil // deleted with its agent, or already finished
	}
	stored, err := s.agentEvals.GetAgentEvalRunCases(ctx, args.RunID)
	if err != nil {
		return fmt.Errorf("read the run's cases: %w", err)
	}
	kept := make(map[int]agentCaseDetail, len(stored))
	for _, c := range stored {
		kept[c.CaseID] = c
	}

	_ = s.agentEvals.UpdateAgentEvalStatus(ctx, args.RunID, "running")

	doc, cerrs, verr := evals.ValidateEvals(args.EvalsJSON)
	if verr != nil || len(cerrs) > 0 {
		return s.failAgentEval(ctx, args, reasonRunSuiteInvalid)
	}
	runnable, skipped := evals.RunnableCases(doc)

	harness := agentJudgeHarness(args.CallerID, args.TargetVendor, args.TargetModel)
	resolved := s.resolveLLM(ctx, harness, args.CollectiveID, evalKeyHolder(args.Payer, args.CallerID), "")

	// Skills are pinned for where the agent answers now, which may not be where
	// it did when the run was queued.
	args.PartnerRuntime = ar.Agent.RuntimeURL != ""
	// A kept case that never reached a model is not an answer: a change since
	// then moves no answer. A run with no copy has only its rows to go by.
	answered := slices.ContainsFunc(stored, func(c agentCaseDetail) bool {
		return run.tested == nil || !c.Skipped && c.ReachabilityError == ""
	})

	var recorded []agentEvalSkillVersion
	if answered {
		recorded = run.SkillVersions
	}
	ctx, err = s.pinAgentEvalSkills(ctx, args, recorded)
	if errors.Is(err, errAgentEvalSkillsMoved) {
		return s.failAgentEval(ctx, args, reasonRunSkillsMoved)
	}
	if err != nil {
		return err // transient — let River retry
	}

	var rows []agentEvalCaseRow
	var reachabilityFailures int
	record := testedRecord{tested: run.tested, partnerRuntime: run.partnerRuntime, answered: answered}

	for _, c := range runnable {
		row, have, err := s.answerAgentEvalCase(ctx, args, c, kept, &record)
		if errors.Is(err, errAgentEvalAgentMoved) {
			return s.failAgentEval(ctx, args, reasonRunAgentMoved)
		}
		if err != nil {
			return err
		}
		if row.ReachabilityError != "" {
			reachabilityFailures++
		} else if !have {
			if err := s.gradeAgentEvalCase(ctx, args, harness, resolved, c, &row); err != nil {
				return err
			}
		}
		rows = append(rows, row)
	}

	for _, c := range skipped {
		row := agentEvalCaseRow{CaseID: c.ID, Prompt: c.Prompt, Skipped: true}
		if err := s.agentEvals.InsertAgentEvalCase(ctx, args.RunID, row); err != nil {
			return fmt.Errorf("record skipped case %d: %w", c.ID, err)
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

// answerAgentEvalCase returns a case's answer: the one an earlier attempt kept,
// or a new one, which it records before anything else can stop the run. graded
// says the case needs no grading.
func (s *server) answerAgentEvalCase(ctx context.Context, args AgentEvalArgs, c evalCase, kept map[int]agentCaseDetail, record *testedRecord) (row agentEvalCaseRow, graded bool, err error) {
	if k, ok := kept[c.ID]; ok {
		row = agentEvalCaseRow{CaseID: k.CaseID, Prompt: k.Prompt, Output: k.Output, Results: k.Results,
			Passes: k.Passes, Total: k.Total, ReachabilityError: k.ReachabilityError}
		return row, k.Total > 0, nil
	}
	mark := &testRun{runID: args.RunID}
	ir, status, err := s.dispatchAgentEvalCase(ctx, args, c.Prompt, mark)
	if err != nil {
		return row, false, err // transient (token mint) — let River retry
	}
	ok := status == http.StatusOK && ir.Status == "ok"
	// Counted before anything else can stop the run: what was recorded was paid.
	s.addAgentRunCalls(ctx, args.RunID, mark.recorded, !ok || mark.recorded == 0)
	if !ok && ctx.Err() != nil {
		return row, false, ctx.Err() // cut short, so there is no answer to keep
	}
	// Before the case is kept, so a kept answer is one the copy describes. A
	// call that failed answered nothing.
	if ok {
		if err := s.noteAnsweredWith(context.WithoutCancel(ctx), args.RunID, mark.saw, record); err != nil {
			return row, false, err
		}
	}
	row = agentEvalCaseRow{CaseID: c.ID, Prompt: c.Prompt}
	if !ok {
		reason := ir.Reason
		if reason == "" {
			reason = "dispatch did not return ok"
		}
		// Prefixed with the dispatch status so a refusal ("denied: …") reads
		// apart from any other non-ok cause ("error: …") and never like a
		// failed assertion or check (ADR-0177 §5).
		row.ReachabilityError = ir.Status + ": " + reason
		row.Results = caseResults{Summary: evals.CaseSummary{Total: 1, Failed: 1}}
	} else {
		output := withoutNUL(extractEvalText(ir.Result, orDefaultField(args.ResponseField)))
		row.Output = firstN(output, 4000)
		row.Results = caseResults{CheckResults: runAgentChecks(c.Checks, output, ir.Safeguards != nil)}
	}
	// The answer is paid for: it is kept even if the job is being stopped.
	if err := s.agentEvals.InsertAgentEvalCase(context.WithoutCancel(ctx), args.RunID, row); err != nil {
		return row, false, fmt.Errorf("record case %d: %w", c.ID, err)
	}
	return row, false, nil
}

// withoutNUL drops the character Postgres refuses in text and jsonb (22021): a
// case that can't be written is paid for again on every attempt.
func withoutNUL(s string) string {
	return strings.ReplaceAll(s, "\x00", "")
}

// gradeAgentEvalCase judges a recorded answer and writes the grade.
func (s *server) gradeAgentEvalCase(ctx context.Context, args AgentEvalArgs, harness registryAgent, resolved *resolvedLLM, c evalCase, row *agentEvalCaseRow) error {
	var asserts []evals.AssertionResult
	if len(c.Assertions) > 0 {
		reply, _, _ := s.runJudgeCall(ctx, args, harness, resolved, agentJudgePrompt(c, row.Output))
		if ctx.Err() != nil {
			return ctx.Err() // the next attempt grades the answer it keeps
		}
		verdicts, judged := parseSingleJudge(reply)
		asserts = evals.AssertionResults(c.Assertions, verdicts, judged)
		for i := range asserts {
			asserts[i].Evidence = withoutNUL(asserts[i].Evidence)
		}
	}
	checks := row.Results.CheckResults
	passes, total := evals.GradeCaseLeg(asserts, checks)
	row.Passes, row.Total = passes, total
	row.Results = caseResults{
		AssertionResults: asserts,
		CheckResults:     checks,
		Summary:          evals.CaseSummary{Passed: passes, Failed: total - passes, Total: total, PassRate: evals.Rate(passes, total)},
	}
	if err := s.agentEvals.InsertAgentEvalCase(context.WithoutCancel(ctx), args.RunID, *row); err != nil {
		return fmt.Errorf("record case %d: %w", c.ID, err)
	}
	return nil
}

// pinAgentEvalSkills loads the agent's enabled skills once for the whole run and
// records their versions. Every case dispatched on the returned context runs
// those versions, even when another is made live meanwhile. recorded, when not
// nil, is what the cases of an earlier attempt ran on: other versions now stop
// the run.
func (s *server) pinAgentEvalSkills(ctx context.Context, args AgentEvalArgs, recorded []agentEvalSkillVersion) (context.Context, error) {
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
		versions = append(versions, agentEvalSkillVersion{SkillID: sk.ID, Name: sk.Name, VersionID: sk.VersionID, Seq: sk.VersionSeq, ContentHash: sk.ContentHash})
	}
	if recorded != nil && !sameSkillVersions(recorded, versions) {
		return ctx, errAgentEvalSkillsMoved
	}
	if err := s.agentEvals.SetAgentEvalSkillVersions(ctx, args.RunID, versions); err != nil {
		return ctx, fmt.Errorf("record skill versions: %w", err)
	}
	return ctx, nil
}

// sameSkillVersions reports whether two lists name the same versions.
func sameSkillVersions(a, b []agentEvalSkillVersion) bool {
	ids := func(vs []agentEvalSkillVersion) []string {
		out := make([]string, 0, len(vs))
		for _, v := range vs {
			out = append(out, v.SkillID+"/"+v.VersionID)
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(ids(a), ids(b))
}

// dispatchAgentEvalCase drives one case through the REAL /v1/interact handler
// chain (ADR-0177 §4), as the runner: a genuinely-minted and genuinely-verified
// session token for them, and the exact wrapped handler the live route uses
// (srv.interactHandler = authn.Middleware(handleInteract)). The context carries
// the test mark. Returns a transient error only for infra failures (token mint);
// a denied or errored interaction is a normal result, graded as a reachability
// failure.
func (s *server) dispatchAgentEvalCase(ctx context.Context, args AgentEvalArgs, prompt string, mark *testRun) (apitypes.InteractResponse, int, error) {
	token, err := s.signer.MintMemberToken(auth.MemberTokenClaims{
		PartnerID:      args.CallerID,
		CollectiveID:   args.CollectiveID,
		CollectiveSlug: args.CollectiveSlug,
		Username:       args.CallerUsername,
		Tier:           "associate",
	}, runnerTokenTTL)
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
	s.interactHandler.ServeHTTP(rec, req.WithContext(withEvalRun(ctx, args.Payer, mark)))
	var ir apitypes.InteractResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &ir)
	return ir, rec.Code, nil
}

// runJudgeCall runs one grading prompt through the metered dispatch, billed as
// source='eval', eval_kind='agent', attributed to the agent under evaluation
// (ADR-0177 §8). The answer's own call is metered by /v1/interact, which the
// test mark tags the same way.
func (s *server) runJudgeCall(ctx context.Context, args AgentEvalArgs, harness registryAgent, resolved *resolvedLLM, prompt string) (string, *LLMResponse, float64) {
	started := time.Now()
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	body, status, resp := invokeAgent(ctx, s.llm, s.logger, harness, payload, resolved, "")
	secs := time.Since(started).Seconds()
	recorded := 0
	if resp != nil && s.emitAgentEvalLLMUsage(ctx, args, resp) {
		recorded = 1
	}
	s.addAgentRunCalls(ctx, args.RunID, recorded, status != "ok" || resp == nil)
	if status != "ok" {
		return "", resp, secs
	}
	return extractEvalText(body, "answer"), resp, secs
}

// emitAgentEvalLLMUsage writes one source=eval, eval_kind=agent llm.usage
// event, attributed to the agent under evaluation (ADR-0177 §8). It names who
// pays as the run's other usage records do (ADR-0156 §4).
func (s *server) emitAgentEvalLLMUsage(ctx context.Context, args AgentEvalArgs, resp *LLMResponse) bool {
	id := uuid.New().String()
	payer, ownerID := args.Payer, args.CallerID
	if payer == "" {
		payer = payerMember
	}
	if payer == payerCollective {
		ownerID = ""
	}
	payload := map[string]any{
		"outbox_id":          id,
		"collective_id":      args.CollectiveID,
		"source":             "eval",
		"vendor":             resp.Vendor,
		"model":              resp.Model,
		"key_source":         resp.KeySource,
		"input_tokens":       resp.Tokens.Input,
		"cache_write_tokens": resp.Tokens.CacheWrite,
		"cache_read_tokens":  resp.Tokens.CacheRead,
		"output_tokens":      resp.Tokens.Output,
		"caller_partner":     args.CallerID,
		"owner_partner":      ownerID,
		"payer":              payer,
		"agent_id":           args.AgentID,
		"occurred_at":        time.Now().UTC().Format(time.RFC3339Nano),
		"eval_kind":          "agent",
		"eval_run_id":        args.RunID,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return false
	}
	if err := s.outbox.InsertOutbox(ctx, id, args.CollectiveID, "llm.usage", b); err != nil {
		s.logger.Error("agent-eval llm.usage emit failed", "err", err)
		return false
	}
	return true
}

// addAgentRunCalls records the calls of a run, so its cost is complete only once
// the ledger has them all. Best-effort: a miss leaves the cost unstated.
func (s *server) addAgentRunCalls(ctx context.Context, runID string, calls int, failed bool) {
	if s.agentEvals == nil {
		return
	}
	n := 0
	if failed {
		n = 1
	}
	if err := s.agentEvals.AddAgentEvalRunCalls(context.WithoutCancel(ctx), runID, calls, n); err != nil {
		s.logger.Error("agent-eval: record run calls failed", "err", err, "run", runID)
	}
}

// failAgentEval records an unrecoverable run as errored, with why. It returns nil
// so River does not retry a job that cannot succeed.
func (s *server) failAgentEval(ctx context.Context, args AgentEvalArgs, reason string) error {
	s.logger.Warn("agent-eval: run ended in error", "run", args.RunID, "agent", args.AgentName, "reason", reason)
	if err := s.agentEvals.FailAgentEvalRun(ctx, args.RunID, reason, args.ContentHash); err != nil {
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
	if err := h.srv.agentEvals.FailAgentEvalRun(ctx, args.RunID, reasonRunAttempts, args.ContentHash); err != nil {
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
