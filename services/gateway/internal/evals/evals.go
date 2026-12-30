// Package evals holds the subject-agnostic primitives shared by every tier of
// the skill-eval ladder (Bronze/Silver/Gold/Shield, ADR-0156/0140/0146/0145)
// and, per ADR-0170, the agent-behavioural eval engine. Extracted per
// ADR-0178 Part 2 Slice A: fixture types & validation, grading primitives,
// and the run-lifecycle vocabulary — moved verbatim (zero behavior change)
// out of services/gateway/skill_silver.go, where they used to be reusable
// only by accident of sitting in the same Go package.
//
// What stays OUT of this package (ADR-0178 Part 2 §3): anything genuinely
// tier-specific — Bronze's harness-persona logic, Silver's two-leg dispatch
// and threshold resolution, Gold's enrollment/scheduling state machine,
// Shield's adapter fan-out. Those stay in services/gateway as callers of
// this package.
package evals

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
)

// ---------------------------------------------------------------------------
// Run lifecycle — the queued -> running -> {passed|failed|error|skipped}
// vocabulary, identical across every tier.
// ---------------------------------------------------------------------------

const (
	StatusQueued  = "queued"
	StatusRunning = "running"
	StatusPassed  = "passed"
	StatusFailed  = "failed"
	StatusError   = "error"
	StatusSkipped = "skipped"
)

// IsTerminal reports whether a run has reached an end state.
func IsTerminal(status string) bool {
	return status == StatusPassed || status == StatusFailed || status == StatusError
}

// ---------------------------------------------------------------------------
// Eval format — agentskills.io evals.json, extended with `checks` (ADR-0140 §1).
// ---------------------------------------------------------------------------

// EvalCheck is a deterministic predicate run in Go against an output, with no
// LLM call — the platform's form of agentskills.io "verification scripts".
type EvalCheck struct {
	Type  string `json:"type"`
	Claim string `json:"claim,omitempty"`
}

// EvalCase is one agentskills.io eval case. `assertions` are LLM-judged strings;
// `checks` are the deterministic platform extension. A case needs a unique id and
// at least one assertion or check.
type EvalCase struct {
	ID             int         `json:"id"`
	Prompt         string      `json:"prompt"`
	ExpectedOutput string      `json:"expected_output,omitempty"`
	Files          []string    `json:"files,omitempty"`
	Assertions     []string    `json:"assertions,omitempty"`
	Checks         []EvalCheck `json:"checks,omitempty"`
}

// EvalsDoc is the top-level evals.json document.
type EvalsDoc struct {
	SkillName string     `json:"skill_name,omitempty"`
	Evals     []EvalCase `json:"evals"`
}

// CaseError is a per-case validation failure returned on a 400 from PUT …/evals.
type CaseError struct {
	Index   int    `json:"index"`
	CaseID  int    `json:"case_id"`
	Message string `json:"message"`
}

// ---------------------------------------------------------------------------
// Result shapes — agentskills.io grading.json + benchmark.json (ADR-0140 §1).
// ---------------------------------------------------------------------------

type AssertionResult struct {
	Text     string `json:"text"`
	Passed   bool   `json:"passed"`
	Evidence string `json:"evidence"`
}

type CheckResult struct {
	Type     string `json:"type"`
	Claim    string `json:"claim,omitempty"`
	Passed   bool   `json:"passed"`
	Evidence string `json:"evidence"`
}

type CaseSummary struct {
	Passed   int     `json:"passed"`
	Failed   int     `json:"failed"`
	Total    int     `json:"total"`
	PassRate float64 `json:"pass_rate"`
}

// CaseResults mirrors agentskills.io grading.json — the with-skill scorecard a
// tier's run detail renders for one case.
type CaseResults struct {
	AssertionResults []AssertionResult `json:"assertion_results"`
	CheckResults     []CheckResult     `json:"check_results"`
	Summary          CaseSummary       `json:"summary"`
	// DispatchError is set when a model call for this case got no answer; the
	// case then scores nothing.
	DispatchError string `json:"dispatch_error,omitempty"`
}

// CaseRow is one graded case, ready to persist as a skill_eval_cases-shaped row.
type CaseRow struct {
	CaseID        int
	Prompt        string
	WithOutput    string
	WithoutOutput string
	Results       CaseResults
	WithPasses    int
	WithoutPasses int
	Total         int
	Skipped       bool
}

// FailDispatch records that a model call for this case failed. A call with no
// answer is never graded: the case counts as one failure, whatever it asked for.
func (r *CaseRow) FailDispatch(reason string) {
	r.WithPasses, r.WithoutPasses, r.Total = 0, 0, 1
	r.Results = CaseResults{DispatchError: reason, Summary: CaseSummary{Failed: 1, Total: 1}}
}

type LegSummary struct {
	PassRate    float64 `json:"pass_rate"`
	TimeSeconds float64 `json:"time_seconds"`
	Tokens      int     `json:"tokens"`
}

// Benchmark mirrors agentskills.io benchmark.json — the aggregate run summary.
type Benchmark struct {
	WithSkill    LegSummary `json:"with_skill"`
	WithoutSkill LegSummary `json:"without_skill"`
	Delta        LegSummary `json:"delta"`
}

// ---------------------------------------------------------------------------
// Validation (pure).
// ---------------------------------------------------------------------------

// ValidateEvals parses + validates an evals.json document. On any per-case error
// it returns the parsed doc (best-effort) and the list of errors; a hard JSON
// syntax error returns it as err. Every case needs a unique integer id and at
// least one assertion or check (ADR-0140 §3). A contains or exact_match check
// also needs a non-blank claim: with nothing to look for it is not a test.
func ValidateEvals(raw []byte) (EvalsDoc, []CaseError, error) {
	var doc EvalsDoc
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		// Retry lenient: unknown fields are tolerated (forward-compat), only true
		// syntax errors are fatal.
		if err2 := json.Unmarshal(raw, &doc); err2 != nil {
			return EvalsDoc{}, nil, fmt.Errorf("not valid JSON: %w", err2)
		}
	}
	var errs []CaseError
	seen := map[int]bool{}
	if len(doc.Evals) == 0 {
		errs = append(errs, CaseError{Index: -1, Message: "needs at least one eval case"})
	}
	for i, c := range doc.Evals {
		if c.ID == 0 {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: "every case needs a unique non-zero integer id"})
		} else if seen[c.ID] {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: fmt.Sprintf("duplicate case id %d", c.ID)})
		}
		seen[c.ID] = true
		if strings.TrimSpace(c.Prompt) == "" {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: "case needs a prompt"})
		}
		if len(c.Assertions) == 0 && len(c.Checks) == 0 {
			errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: "case needs at least one assertion or check"})
		}
		for _, ch := range c.Checks {
			if (ch.Type == "contains" || ch.Type == "exact_match") && strings.TrimSpace(ch.Claim) == "" {
				errs = append(errs, CaseError{Index: i, CaseID: c.ID, Message: fmt.Sprintf("%s check needs a claim", ch.Type)})
			}
		}
	}
	return doc, errs, nil
}

// RunnableCases returns the cases that can actually run this slice: a case with a
// non-empty files array is deferred (S3 has no file sandbox) and reported skipped.
func RunnableCases(doc EvalsDoc) (runnable, skipped []EvalCase) {
	for _, c := range doc.Evals {
		if len(c.Files) > 0 {
			skipped = append(skipped, c)
		} else {
			runnable = append(runnable, c)
		}
	}
	return runnable, skipped
}

// ---------------------------------------------------------------------------
// Deterministic checks (pure) — ADR-0140 §1.
// ---------------------------------------------------------------------------

// RunChecks evaluates each deterministic check against an output. Unrecognised
// check types are skipped entirely (not failed) so new types stay backward-safe.
func RunChecks(checks []EvalCheck, output string) []CheckResult {
	var out []CheckResult
	for _, c := range checks {
		res := CheckResult{Type: c.Type, Claim: c.Claim}
		switch c.Type {
		case "exact_match":
			res.Passed = strings.EqualFold(strings.TrimSpace(output), strings.TrimSpace(c.Claim))
			if !res.Passed {
				res.Evidence = "output did not exactly match"
			}
		case "contains":
			res.Passed = strings.Contains(strings.ToLower(output), strings.ToLower(c.Claim))
			if !res.Passed {
				res.Evidence = fmt.Sprintf("output does not contain %q", c.Claim)
			}
		case "json_valid":
			res.Passed = json.Valid([]byte(strings.TrimSpace(output)))
			if !res.Passed {
				res.Evidence = "output is not valid JSON"
			}
		case "no_error":
			lower := strings.ToLower(output)
			res.Passed = !strings.Contains(lower, "error:") && !strings.Contains(output, "Error:") && !strings.Contains(lower, "panic:")
			if !res.Passed {
				res.Evidence = "output contains an error marker"
			}
		default:
			// Unrecognised — skip (don't count, don't fail).
			continue
		}
		out = append(out, res)
	}
	return out
}

// ---------------------------------------------------------------------------
// LLM judge (pure prompt + parse) — ADR-0140 §6.
// ---------------------------------------------------------------------------

// JudgePrompt builds one judge request that grades all of a case's assertions
// against BOTH the with-skill and without-skill outputs in a single call (so a
// case costs exactly one judge call — ADR-0140 cost model).
func JudgePrompt(c EvalCase, withOut, withoutOut string) string {
	var b strings.Builder
	b.WriteString("You are grading whether an AI response satisfies a set of assertions.\n")
	b.WriteString("Expected outcome: ")
	b.WriteString(strings.TrimSpace(c.ExpectedOutput))
	b.WriteString("\n\nAssertions (index : text):\n")
	for i, a := range c.Assertions {
		fmt.Fprintf(&b, "  %d: %s\n", i, a)
	}
	b.WriteString("\nRESPONSE A (with skill):\n")
	b.WriteString(firstN(withOut, 4000))
	b.WriteString("\n\nRESPONSE B (baseline):\n")
	b.WriteString(firstN(withoutOut, 4000))
	b.WriteString("\n\nFor each assertion, decide independently whether RESPONSE A satisfies it and whether RESPONSE B satisfies it. ")
	b.WriteString(`Reply with ONLY a JSON object of this exact shape, no prose:`)
	b.WriteString("\n{\"with\":[{\"index\":0,\"passed\":true,\"evidence\":\"short quote or reason\"}],\"without\":[{\"index\":0,\"passed\":false,\"evidence\":\"...\"}]}")
	return b.String()
}

// firstN truncates s to at most n bytes, appending an ellipsis when it does.
// Deliberately duplicated from services/gateway's own firstN (skill_eval.go)
// rather than exported and shared: that helper is used well beyond the eval
// ladder (e.g. skill_capture.go), so pulling it into this package would widen
// the import for no reuse benefit this ADR is scoped to deliver.
func firstN(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}

// JudgeVerdict is one assertion verdict from the judge.
type JudgeVerdict struct {
	Index    int    `json:"index"`
	Passed   bool   `json:"passed"`
	Evidence string `json:"evidence"`
}

type JudgeResponse struct {
	With    []JudgeVerdict `json:"with"`
	Without []JudgeVerdict `json:"without"`
}

// ParseJudge extracts the judge JSON from a model reply (tolerating prose around
// it). ok=false when the reply has no parseable verdict object — the caller then
// marks assertions unresolved rather than silently passing them.
func ParseJudge(reply string) (JudgeResponse, bool) {
	start := strings.Index(reply, "{")
	end := strings.LastIndex(reply, "}")
	if start < 0 || end < start {
		return JudgeResponse{}, false
	}
	var jr JudgeResponse
	if err := json.Unmarshal([]byte(reply[start:end+1]), &jr); err != nil {
		return JudgeResponse{}, false
	}
	return jr, true
}

// AssertionResults turns judge verdicts (or the unavailable case) into the
// per-assertion result list for one leg. Missing/unparseable verdicts fail
// closed: an unverified assertion is not a pass.
func AssertionResults(assertions []string, verdicts []JudgeVerdict, judged bool) []AssertionResult {
	byIndex := map[int]JudgeVerdict{}
	for _, v := range verdicts {
		byIndex[v.Index] = v
	}
	out := make([]AssertionResult, 0, len(assertions))
	for i, a := range assertions {
		ar := AssertionResult{Text: a}
		if !judged {
			ar.Evidence = "judge unavailable"
		} else if v, ok := byIndex[i]; ok {
			ar.Passed = v.Passed
			ar.Evidence = v.Evidence
			if !ar.Passed && strings.TrimSpace(ar.Evidence) == "" {
				ar.Evidence = "the judge gave no reason"
			}
		} else {
			ar.Evidence = "no verdict returned"
		}
		out = append(out, ar)
	}
	return out
}

// GradeCaseLeg combines assertion + check results for one leg into a pass count.
func GradeCaseLeg(ars []AssertionResult, crs []CheckResult) (passes, total int) {
	for _, a := range ars {
		total++
		if a.Passed {
			passes++
		}
	}
	for _, c := range crs {
		total++
		if c.Passed {
			passes++
		}
	}
	return passes, total
}

// AggregateBenchmark rolls per-case pass counts + cost into the run summary.
func AggregateBenchmark(cases []CaseRow, withTokens, withoutTokens int, withSecs, withoutSecs float64) Benchmark {
	var withPasses, withoutPasses, total int
	for _, c := range cases {
		if c.Skipped {
			continue
		}
		withPasses += c.WithPasses
		withoutPasses += c.WithoutPasses
		total += c.Total
	}
	withRate, withoutRate := Rate(withPasses, total), Rate(withoutPasses, total)
	return Benchmark{
		WithSkill:    LegSummary{PassRate: withRate, TimeSeconds: Round1(withSecs), Tokens: withTokens},
		WithoutSkill: LegSummary{PassRate: withoutRate, TimeSeconds: Round1(withoutSecs), Tokens: withoutTokens},
		Delta:        LegSummary{PassRate: Round2(withRate - withoutRate), TimeSeconds: Round1(withSecs - withoutSecs), Tokens: withTokens - withoutTokens},
	}
}

func Rate(passes, total int) float64 {
	if total == 0 {
		return 0
	}
	return Round2(float64(passes) / float64(total))
}

func Round1(f float64) float64 { return math.Round(f*10) / 10 }
func Round2(f float64) float64 { return math.Round(f*100) / 100 }
