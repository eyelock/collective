// Silver eval River worker (ADR-0140 §5/§6). A Silver run is a background job:
// for each case it runs the prompt twice (skill injected vs no-skill baseline),
// grades deterministic checks in Go and subjective assertions with one LLM-judge
// call, writes a per-case scorecard row, and finalises the parent run with the
// aggregate benchmark + Silver grade. It rides the gateway's pgxpool and reuses
// the same metered LLM dispatch the live runtime uses.
package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/riverqueue/river"

	"github.com/eyelock/collective/services/gateway/internal/evals"
)

// riverEnqueuer is the production evalJobEnqueuer — it inserts River jobs on the
// gateway's pgxpool-backed client.
type riverEnqueuer struct{ client *river.Client[pgx.Tx] }

func (e riverEnqueuer) enqueueSilver(ctx context.Context, args SilverEvalArgs) error {
	_, err := e.client.Insert(ctx, args, nil)
	return err
}

// SilverEvalWorker drives one Silver run. It holds the server so it can reuse
// skill loading, the metered LLM dispatch, and the persistence seam.
type SilverEvalWorker struct {
	river.WorkerDefaults[SilverEvalArgs]
	srv *server
}

// Timeout bounds a single run; a 10-case suite is 30 model round-trips.
func (w *SilverEvalWorker) Timeout(*river.Job[SilverEvalArgs]) time.Duration {
	return 10 * time.Minute
}

// Work is River's entry point.
func (w *SilverEvalWorker) Work(ctx context.Context, job *river.Job[SilverEvalArgs]) error {
	return w.srv.runSilver(ctx, job.Args)
}

// runSilver executes a queued Silver run end to end. Terminal failures (a deleted
// skill, unreadable evals) are recorded as status='error' and swallowed (return
// nil) so River does not retry a job that can never succeed; transient infra
// errors return an error so River's bounded retry applies.
func (s *server) runSilver(ctx context.Context, args SilverEvalArgs) error {
	_ = s.silver.UpdateRunStatus(ctx, args.RunID, evals.StatusRunning)

	// Silver examines the version frozen at submit; Gold monitors what agents
	// run, so it reads live (ADR-0186). Both take the evals from that version.
	versionID := args.VersionID
	if args.RunKind == "gold" {
		versionID = ""
	}
	sk, ok := s.evalLoader.loadSkillVersion(ctx, args.SkillID, args.CollectiveID, versionID)
	if !ok {
		s.logger.Error("silver: skill load failed", "run", args.RunID, "skill", args.SkillID, "version", versionID)
		return s.failSilver(ctx, args)
	}
	if len(sk.Evals) == 0 {
		return s.failSilver(ctx, args)
	}
	doc, cerrs, verr := evals.ValidateEvals(sk.Evals)
	if verr != nil || len(cerrs) > 0 {
		return s.failSilver(ctx, args)
	}
	runnable, skipped := evals.RunnableCases(doc)

	harness := silverHarness(args.CallerID, args.TargetVendor, args.TargetModel)
	resolved := s.resolveLLM(ctx, harness, args.CollectiveID, evalKeyHolder(args.Payer, args.CallerID), "")
	withCtx := composeOneSovereignSkill(ctx, sk, args.CollectiveSlug, s.nativeCap)

	// The Dispatcher/Judge closures own everything Silver-specific about
	// producing a case's output (metered dispatch, skill injection, harness
	// persona); evals.CaseRunner owns the shared dispatch-then-grade loop
	// (ADR-0178 Part 2 Slice B).
	//
	// A model call that fails is not an answer (ADR-0159 §2): the run counts
	// them and finishes 'failed' if there was any ('error' for Gold).
	var failedCalls int
	var judgeFailed bool
	// Counted by runEvalLeg, so the run's cost can say when it is complete.
	var calls int
	args.calls = &calls
	runner := evals.CaseRunner{
		Dispatch: func(ctx context.Context, c evals.EvalCase) evals.DispatchResult {
			withOut, wResp, wSecs, withOK := s.runEvalLeg(ctx, args, harness, resolved, c.Prompt, withCtx)
			withoutOut, woResp, woSecs, withoutOK := s.runEvalLeg(ctx, args, harness, resolved, c.Prompt, "")
			var failed []string
			if !withOK {
				failedCalls++
				failed = append(failed, "with the skill")
			}
			if !withoutOK {
				failedCalls++
				failed = append(failed, "without the skill (baseline)")
			}
			var reason string
			if len(failed) > 0 {
				reason = "the model call failed " + strings.Join(failed, " and ")
			}
			return evals.DispatchResult{
				WithOutput: firstN(withOut, 4000), WithoutOutput: firstN(withoutOut, 4000),
				WithTokens: tokensOf(wResp), WithoutTokens: tokensOf(woResp),
				WithSeconds: wSecs, WithoutSeconds: woSecs,
				Error: reason,
			}
		},
		Judge: func(ctx context.Context, c evals.EvalCase, withOut, withoutOut string) (string, int, float64) {
			reply, jResp, jSecs, ok := s.runEvalLeg(ctx, args, harness, resolved, evals.JudgePrompt(c, withOut, withoutOut), "")
			if !ok {
				failedCalls++
				judgeFailed = true
			}
			return reply, tokensOf(jResp), jSecs
		},
	}

	var rows []evalCaseRow
	var withTokens, withoutTokens int
	var withSecs, withoutSecs float64

	for _, c := range runnable {
		judgeFailed = false
		outcome := runner.RunCase(ctx, c)
		if judgeFailed {
			outcome.Row.FailDispatch("the model call to the judge failed")
		}
		rows = append(rows, outcome.Row)
		withTokens += outcome.WithTokens
		withoutTokens += outcome.WithoutTokens
		withSecs += outcome.WithSeconds
		withoutSecs += outcome.WithoutSeconds
		if err := s.silver.InsertEvalCase(ctx, args.RunID, outcome.Row); err != nil {
			s.logger.Error("silver: insert case failed", "run", args.RunID, "case", c.ID, "err", err)
		}
	}

	for _, c := range skipped {
		row := evalCaseRow{CaseID: c.ID, Prompt: c.Prompt, Skipped: true}
		if err := s.silver.InsertEvalCase(ctx, args.RunID, row); err != nil {
			s.logger.Error("silver: insert skipped case failed", "run", args.RunID, "case", c.ID, "err", err)
		}
	}

	bench := evals.AggregateBenchmark(rows, withTokens, withoutTokens, withSecs, withoutSecs)

	// S4 trigger leg: run the description-selection eval against synthetic decoys.
	trig, failedTriggerCalls := s.runTriggerLeg(ctx, args, sk, harness, resolved, doc.Evals)
	failedCalls += failedTriggerCalls

	grade := silverGrade(bench, args.AppliedThreshold, trig)
	if failedCalls > 0 {
		grade = evals.StatusFailed
		// A scheduled Gold check with a missing answer proved nothing, so it
		// is not a result: 'error' keeps it out of the grade and out of later
		// comparisons.
		if args.RunKind == "gold" {
			grade = evals.StatusError
		}
	}
	benchJSON, _ := json.Marshal(benchmarkDoc{RunSummary: bench, Trigger: trig})
	// Gold always pins (ADR-0146 §3); a plain Silver run only does when the
	// Partner supplied an optional target — either way, an explicit pin is
	// immune to the collective default changing under it (ADR-0148 §2).
	modelPinned := args.TargetVendor != "" || args.TargetModel != ""
	// The hash of the version this run loaded, not Gold's enqueue-time value
	// (args.GoldContentHash): a version cannot change, so this is exactly the
	// content the cases ran against (ADR-0148 §1, ADR-0186 §2).
	// Before the run reads as finished, so its cost is never read without them.
	s.addRunCalls(ctx, args.RunID, calls, failedCalls)
	if err := s.silver.CompleteRun(ctx, args.RunID, grade, resolved.Vendor, resolved.Model, sk.ContentHash, modelPinned, benchJSON); err != nil {
		return err // transient — retry the finalise
	}
	s.logger.Info("silver: run complete", "run", args.RunID, "kind", args.RunKind, "grade", grade,
		"with_rate", bench.WithSkill.PassRate, "without_rate", bench.WithoutSkill.PassRate, "failed_calls", failedCalls)

	// Gold-only: update the target's schedule/hash and alert on regression
	// (ADR-0146 §5/§7) — Silver runs never reach here (RunKind == "silver").
	if args.RunKind == "gold" {
		s.finishGoldRun(ctx, args, bench.WithSkill.PassRate, grade)
	}
	// Routing-sweep-only (ADR-0159 §3-§5, issue #503): re-derive the skill's
	// routable bar once this pinned candidate-model run is terminal.
	if args.RunKind == "routing" {
		s.finishRoutingSweepRun(ctx, args)
	}
	return nil
}

// silverHarness is the neutral persona a run dispatches as. The submit handler
// builds the same one to check there is a key before the run starts.
func silverHarness(callerID, targetVendor, targetModel string) registryAgent {
	return registryAgent{
		Name:          "skill-eval-harness",
		OwnerPartner:  callerID,
		SystemPrompt:  evalHarnessPrompt,
		ResponseField: "answer",
		// An explicit target pins the harness ahead of every other resolution
		// tier (ADR-0146 §3) — Gold always sets this; Silver only on request.
		PreferredVendor: targetVendor,
		PreferredModel:  targetModel,
	}
}

// alertPartner is who a Gold run's alerts go to: the enrolling member. A job
// queued before the field existed was run as that member.
func (a SilverEvalArgs) alertPartner() string {
	if a.EnrolledBy != "" {
		return a.EnrolledBy
	}
	return a.CallerID
}

// usagePayer is who pays for a run's calls: the payer a run a member started
// was given (ADR-0156 §4), a Gold check started by hand included. A Silver job
// queued before the setting existed has none and is the member's. A scheduled
// Gold run has none and keeps Gold's rules (ADR-0146), as routing sweeps
// (ADR-0159) do. Args with no run name no payer.
func (a SilverEvalArgs) usagePayer() string {
	switch {
	case a.RunID == "" || a.RunKind == "routing":
		return ""
	case a.Payer == payerCollective:
		return payerCollective
	case a.RunKind == "gold" && a.Payer != payerMember:
		return ""
	}
	return payerMember
}

// runEvalLeg runs one prompt through the metered dispatch and meters the spend.
// Returns the answer text, the raw LLM response (for tokens), wall seconds, and
// whether the model answered: when ok is false the text is not an answer.
func (s *server) runEvalLeg(ctx context.Context, args SilverEvalArgs, harness registryAgent, resolved *resolvedLLM, prompt, skillsContext string) (string, *LLMResponse, float64, bool) {
	started := time.Now()
	payload, _ := json.Marshal(map[string]string{"query": prompt})
	body, status, resp := invokeAgent(ctx, s.llm, s.logger, harness, payload, resolved, skillsContext)
	secs := time.Since(started).Seconds()
	if resp != nil {
		kind := args.RunKind
		if kind == "" {
			kind = "silver"
		}
		s.emitEvalRunUsage(ctx, args.CollectiveID, args.CallerID, args.usagePayer(), args.SkillID, kind, args.RunID, resp)
		if args.calls != nil {
			*args.calls++
		}
	}
	if status != "ok" {
		return "", resp, secs, false
	}
	return extractEvalText(body, "answer"), resp, secs, true
}

// failSilver records an unrecoverable run as errored. Returns nil so River does
// not retry a job that cannot succeed. A routing run still counts towards its
// sweep, which would otherwise wait for it for good.
func (s *server) failSilver(ctx context.Context, args SilverEvalArgs) error {
	if err := s.silver.CompleteRun(ctx, args.RunID, evals.StatusError, "", "", "", false, json.RawMessage(`{}`)); err != nil {
		s.logger.Error("silver: mark errored failed", "run", args.RunID, "err", err)
	}
	if args.RunKind == "routing" {
		s.finishRoutingSweepRun(ctx, args)
	}
	return nil
}

func tokensOf(resp *LLMResponse) int {
	if resp == nil {
		return 0
	}
	return resp.Tokens.Total
}

// runTriggerLeg runs the S4 trigger eval (ADR-0142): generates synthetic decoys,
// then for each eval case asks the trigger judge whether this skill's description
// is selected when presented alongside the decoys. Returns nil on any fatal
// infra failure (missing description) so a failed trigger leg degrades to nil
// rather than erroring the whole run — the nil trig is then treated as a failed
// trigger gate by silverGrade. The int counts model calls that got no answer.
func (s *server) runTriggerLeg(ctx context.Context, args SilverEvalArgs, sk evalSkillData, harness registryAgent, resolved *resolvedLLM, cases []evalCase) (*triggerSummary, int) {
	var fm struct {
		Description string `json:"description"`
	}
	_ = jsonUnmarshal(sk.Frontmatter, &fm)
	desc := fm.Description
	if desc == "" {
		s.logger.Warn("trigger: skill has no description, trigger gate failed", "skill", args.SkillID)
		return &triggerSummary{Score: 0, Passed: false}, 0
	}

	// Load sibling descriptions; supplement with synthetic decoys regardless.
	siblings, _ := s.silver.LoadSiblingDescriptions(ctx, args.SkillID, sk.WorkspaceID)

	// Generate synthetic near-miss decoys via one LLM call.
	var failed int
	decoysReply, _, _, ok := s.runEvalLeg(ctx, args, harness, resolved, syntheticDecoyPrompt(sk.Name, desc), "")
	if !ok {
		failed++
	}
	synthetic := parseSyntheticDecoys(decoysReply)

	// Merge siblings + synthetic; deduplicate against the skill's own description.
	seen := map[string]bool{desc: true}
	var decoys []string
	for _, d := range append(siblings, synthetic...) {
		if !seen[d] {
			seen[d] = true
			decoys = append(decoys, d)
		}
	}
	if len(decoys) == 0 {
		// Infra failure — LLM couldn't generate decoys. Skip the gate rather than
		// failing the run for a reason unrelated to description quality.
		s.logger.Warn("trigger: could not generate any decoys, skipping trigger gate", "skill", args.SkillID)
		return nil, failed
	}

	// Run the judge for each case prompt.
	const triggerThreshold = 0.75
	var results []triggerCaseResult
	for _, c := range cases {
		if c.Prompt == "" {
			continue
		}
		reply, _, _, answered := s.runEvalLeg(ctx, args, harness, resolved, triggerJudgePrompt(desc, decoys, c.Prompt), "")
		v, ok := parseTriggerVerdict(reply)
		selected := ok && v.Index == 0
		evidence := ""
		if ok {
			evidence = v.Evidence
		}
		if !answered {
			failed++
			evidence = "the model call failed"
		} else if !selected && strings.TrimSpace(evidence) == "" {
			// Every case that fails says why.
			if ok {
				evidence = "the judge did not pick this skill, and gave no reason"
			} else {
				evidence = "the judge's reply could not be read"
			}
		}
		results = append(results, triggerCaseResult{Prompt: c.Prompt, Selected: selected, Evidence: evidence})
	}

	score := scoreTrigger(results)
	return &triggerSummary{
		Score:  score,
		Passed: score+1e-9 >= triggerThreshold,
		Cases:  results,
		Decoys: decoys,
	}, failed
}

// jsonUnmarshal is a nil-safe wrapper used internally by the worker.
func jsonUnmarshal(raw []byte, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}
