package evals

import "context"

// ADR-0178 Part 2 Slice B — the shared case-loop shape: dispatch a case (one
// or two legs), grade it against checks + (optionally) the judge, produce a
// graded row. Silver's with/without-skill duality and, per ADR-0170, an
// agent-eval's single-leg dispatch are both callers of this ONE grading path
// instead of hand-written copies of it.
//
// Bronze (skill_eval.go) is deliberately NOT wired into this — see that
// file's package doc. Bronze has no evals.json case loop at all (one
// synthetic smoke prompt, graded by libs/skillspec conformance + "did the
// skill load", not by RunChecks/AssertionResults). Forcing it through
// CaseRunner's checks/assertions grading would be inventing a case format
// Bronze doesn't have, purely to satisfy the shape — the same
// abstraction-for-its-own-sake this ADR explicitly declines for Shield in
// Slice C (§Part 2 item 3). Named here rather than silently skipped.

// DispatchResult is what producing a case's model output(s) yields. Silver
// supplies both WithOutput (skill injected) and WithoutOutput (baseline); a
// future single-leg dispatcher (an agent-eval's real /v1/interact call, ADR-
// 0170 §5) leaves WithoutOutput empty and WithoutTokens/WithoutSeconds zero.
type DispatchResult struct {
	WithOutput     string
	WithoutOutput  string
	WithTokens     int
	WithoutTokens  int
	WithSeconds    float64
	WithoutSeconds float64
	// Error says which model call got no answer; empty when every leg answered.
	Error string
}

// Dispatcher produces the model output(s) for one case. The caller's closure
// owns everything about the model call — metered dispatch, skill injection,
// harness persona — CaseRunner only needs the resulting text + cost.
type Dispatcher func(ctx context.Context, c EvalCase) DispatchResult

// JudgeFunc grades all of a case's assertions against both legs in a single
// call (ADR-0140 cost model) and reports its own token/time cost. nil when a
// tier never uses the LLM judge (a checks-only case, or a tier that doesn't
// grade assertions at all).
type JudgeFunc func(ctx context.Context, c EvalCase, withOut, withoutOut string) (reply string, tokens int, seconds float64)

// CaseOutcome is one graded case plus the token/time cost attributed to each
// leg — judge cost is folded into the with-leg's totals (matching how Silver
// always billed it, one leg is where the "real" model call the judge grades
// happened).
type CaseOutcome struct {
	Row            CaseRow
	WithTokens     int
	WithoutTokens  int
	WithSeconds    float64
	WithoutSeconds float64
}

// CaseRunner owns "dispatch a case, grade it, produce a CaseOutcome" — the
// loop shape every case/judge-based tier shares.
type CaseRunner struct {
	Dispatch Dispatcher
	Judge    JudgeFunc
}

// RunCase dispatches one case, runs deterministic checks against both legs,
// runs the judge once (if the case has assertions and a Judge is configured),
// and grades both legs into a CaseRow. A failed dispatch is not graded at all.
func (r CaseRunner) RunCase(ctx context.Context, c EvalCase) CaseOutcome {
	d := r.Dispatch(ctx, c)

	row := CaseRow{CaseID: c.ID, Prompt: c.Prompt, WithOutput: d.WithOutput, WithoutOutput: d.WithoutOutput}
	withTokens, withoutTokens := d.WithTokens, d.WithoutTokens
	withSeconds, withoutSeconds := d.WithSeconds, d.WithoutSeconds

	if d.Error != "" {
		row.FailDispatch(d.Error)
		return CaseOutcome{Row: row, WithTokens: withTokens, WithoutTokens: withoutTokens, WithSeconds: withSeconds, WithoutSeconds: withoutSeconds}
	}

	withChecks := RunChecks(c.Checks, d.WithOutput)
	withoutChecks := RunChecks(c.Checks, d.WithoutOutput)

	var withAsserts, withoutAsserts []AssertionResult
	if len(c.Assertions) > 0 && r.Judge != nil {
		reply, jTokens, jSeconds := r.Judge(ctx, c, d.WithOutput, d.WithoutOutput)
		withTokens += jTokens
		withSeconds += jSeconds
		jr, judged := ParseJudge(reply)
		withAsserts = AssertionResults(c.Assertions, jr.With, judged)
		withoutAsserts = AssertionResults(c.Assertions, jr.Without, judged)
	}

	wp, total := GradeCaseLeg(withAsserts, withChecks)
	wop, _ := GradeCaseLeg(withoutAsserts, withoutChecks)
	row.WithPasses, row.WithoutPasses, row.Total = wp, wop, total
	row.Results = CaseResults{
		AssertionResults: withAsserts,
		CheckResults:     withChecks,
		Summary:          CaseSummary{Passed: wp, Failed: total - wp, Total: total, PassRate: Rate(wp, total)},
	}

	return CaseOutcome{Row: row, WithTokens: withTokens, WithoutTokens: withoutTokens, WithSeconds: withSeconds, WithoutSeconds: withoutSeconds}
}
