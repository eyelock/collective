package evals

import (
	"strings"
	"testing"
)

// Moved verbatim from services/gateway/skill_silver_test.go (ADR-0178 Part 2
// Slice A) — same assertions, package-qualified names.

func TestValidateEvals(t *testing.T) {
	t.Run("valid", func(t *testing.T) {
		doc, errs, err := ValidateEvals([]byte(`{"evals":[{"id":1,"prompt":"hi","checks":[{"type":"no_error"}]}]}`))
		if err != nil || len(errs) != 0 || len(doc.Evals) != 1 {
			t.Fatalf("want valid, got errs=%v err=%v", errs, err)
		}
	})
	t.Run("missing id + no assertions/checks", func(t *testing.T) {
		_, errs, _ := ValidateEvals([]byte(`{"evals":[{"prompt":"hi"}]}`))
		if len(errs) < 2 {
			t.Fatalf("want id + assertions/checks errors, got %v", errs)
		}
	})
	t.Run("duplicate id", func(t *testing.T) {
		_, errs, _ := ValidateEvals([]byte(`{"evals":[{"id":1,"prompt":"a","checks":[{"type":"no_error"}]},{"id":1,"prompt":"b","checks":[{"type":"no_error"}]}]}`))
		if len(errs) == 0 {
			t.Fatal("want duplicate-id error")
		}
	})
	t.Run("empty suite", func(t *testing.T) {
		_, errs, _ := ValidateEvals([]byte(`{"evals":[]}`))
		if len(errs) == 0 {
			t.Fatal("want at-least-one-case error")
		}
	})
	t.Run("contains and exact_match need a claim", func(t *testing.T) {
		_, errs, _ := ValidateEvals([]byte(`{"evals":[{"id":1,"prompt":"a","checks":[{"type":"contains"},{"type":"exact_match","claim":" "},{"type":"json_valid"}]}]}`))
		if len(errs) != 2 || errs[0].CaseID != 1 || !strings.HasPrefix(errs[0].Message, "contains ") || !strings.HasPrefix(errs[1].Message, "exact_match ") {
			t.Fatalf("want one error per empty check, naming its type, got %v", errs)
		}
	})
	t.Run("syntax error", func(t *testing.T) {
		if _, _, err := ValidateEvals([]byte(`{bad`)); err == nil {
			t.Fatal("want syntax error")
		}
	})
}

func TestRunChecks(t *testing.T) {
	out := RunChecks([]EvalCheck{
		{Type: "no_error"},
		{Type: "contains", Claim: "7101"},
		{Type: "json_valid"},
		{Type: "exact_match", Claim: "hello"},
		{Type: "mystery"}, // unrecognised → skipped
	}, "the port is 7101 and there is no problem")
	if len(out) != 4 {
		t.Fatalf("unrecognised check must be skipped, got %d results", len(out))
	}
	if !out[0].Passed { // no_error
		t.Error("no_error should pass on clean text")
	}
	if !out[1].Passed { // contains 7101
		t.Error("contains should pass")
	}
	if out[2].Passed { // not valid JSON
		t.Error("json_valid should fail on prose")
	}
	if out[3].Passed { // not exact
		t.Error("exact_match should fail")
	}
	if r := RunChecks([]EvalCheck{{Type: "no_error"}}, "fatal error: boom"); r[0].Passed {
		t.Error("no_error should fail when an error marker is present")
	}
}

func TestParseJudgeAndAssertionResults(t *testing.T) {
	jr, ok := ParseJudge(`sure: {"with":[{"index":0,"passed":true,"evidence":"yes"}],"without":[{"index":0,"passed":false,"evidence":"no"}]}`)
	if !ok || len(jr.With) != 1 || !jr.With[0].Passed {
		t.Fatalf("ParseJudge failed: %+v ok=%v", jr, ok)
	}
	if _, ok := ParseJudge("no json here"); ok {
		t.Error("ParseJudge should report not-ok on garbage")
	}
	// judged with a verdict.
	ars := AssertionResults([]string{"a"}, jr.With, true)
	if !ars[0].Passed {
		t.Error("assertion should reflect the verdict")
	}
	// not judged → fail closed.
	un := AssertionResults([]string{"a"}, nil, false)
	if un[0].Passed || un[0].Evidence != "judge unavailable" {
		t.Errorf("unjudged assertion must fail closed, got %+v", un[0])
	}
	// judged but no matching verdict → fail closed.
	missing := AssertionResults([]string{"a", "b"}, jr.With, true)
	if missing[1].Passed {
		t.Error("assertion without a verdict must not pass")
	}
}

func TestGradeAndAggregate(t *testing.T) {
	wp, total := GradeCaseLeg(
		[]AssertionResult{{Passed: true}, {Passed: false}},
		[]CheckResult{{Passed: true}},
	)
	if wp != 2 || total != 3 {
		t.Fatalf("GradeCaseLeg = %d/%d, want 2/3", wp, total)
	}
	rows := []CaseRow{
		{WithPasses: 3, WithoutPasses: 1, Total: 4},
		{Skipped: true, Total: 0},
	}
	b := AggregateBenchmark(rows, 100, 60, 4, 3)
	if b.WithSkill.PassRate != 0.75 || b.WithoutSkill.PassRate != 0.25 {
		t.Fatalf("benchmark rates wrong: %+v", b)
	}
	if b.Delta.PassRate != 0.5 {
		t.Errorf("delta = %v, want 0.5", b.Delta.PassRate)
	}
}

func TestRunnableCases(t *testing.T) {
	doc := EvalsDoc{Evals: []EvalCase{
		{ID: 1, Prompt: "a", Checks: []EvalCheck{{Type: "no_error"}}},
		{ID: 2, Prompt: "b", Files: []string{"in.txt"}, Checks: []EvalCheck{{Type: "no_error"}}},
	}}
	run, skip := RunnableCases(doc)
	if len(run) != 1 || len(skip) != 1 {
		t.Fatalf("runnable=%d skipped=%d, want 1/1", len(run), len(skip))
	}
}

func TestJudgePrompt(t *testing.T) {
	p := JudgePrompt(EvalCase{Assertions: []string{"names the port"}}, "with out", "base out")
	if !strings.Contains(p, "names the port") || !strings.Contains(p, "RESPONSE A") {
		t.Error("judge prompt missing assertion or leg labels")
	}
}

func TestIsTerminal(t *testing.T) {
	for _, s := range []string{StatusPassed, StatusFailed, StatusError} {
		if !IsTerminal(s) {
			t.Errorf("%q should be terminal", s)
		}
	}
	for _, s := range []string{StatusQueued, StatusRunning} {
		if IsTerminal(s) {
			t.Errorf("%q should not be terminal", s)
		}
	}
}
