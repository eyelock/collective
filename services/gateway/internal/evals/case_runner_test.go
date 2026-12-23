package evals

import (
	"context"
	"testing"
)

func TestCaseRunner_ChecksOnly_NoJudge(t *testing.T) {
	r := CaseRunner{
		Dispatch: func(_ context.Context, c EvalCase) DispatchResult {
			return DispatchResult{WithOutput: "the port is 7101", WithoutOutput: "no idea", WithTokens: 10, WithoutTokens: 5, WithSeconds: 1, WithoutSeconds: 0.5}
		},
	}
	c := EvalCase{ID: 1, Prompt: "what port?", Checks: []EvalCheck{{Type: "contains", Claim: "7101"}}}
	out := r.RunCase(context.Background(), c)
	if out.Row.WithPasses != 1 || out.Row.Total != 1 {
		t.Fatalf("with leg should pass the contains check, got %+v", out.Row)
	}
	if out.Row.WithoutPasses != 0 {
		t.Fatalf("without leg should fail the contains check, got %+v", out.Row)
	}
	if out.WithTokens != 10 || out.WithoutTokens != 5 {
		t.Errorf("tokens not passed through: %+v", out)
	}
}

func TestCaseRunner_AssertionsUseJudgeOnce(t *testing.T) {
	judgeCalls := 0
	r := CaseRunner{
		Dispatch: func(_ context.Context, c EvalCase) DispatchResult {
			return DispatchResult{WithOutput: "with-out", WithoutOutput: "without-out", WithTokens: 10, WithoutTokens: 5}
		},
		Judge: func(_ context.Context, c EvalCase, withOut, withoutOut string) (string, int, float64) {
			judgeCalls++
			if withOut != "with-out" || withoutOut != "without-out" {
				t.Errorf("judge got wrong legs: %q %q", withOut, withoutOut)
			}
			return `{"with":[{"index":0,"passed":true,"evidence":"yes"}],"without":[{"index":0,"passed":false,"evidence":"no"}]}`, 20, 2
		},
	}
	c := EvalCase{ID: 1, Prompt: "p", Assertions: []string{"a claim"}}
	out := r.RunCase(context.Background(), c)
	if judgeCalls != 1 {
		t.Fatalf("judge should be called exactly once per case, got %d", judgeCalls)
	}
	if out.Row.WithPasses != 1 || out.Row.WithoutPasses != 0 {
		t.Fatalf("expected with=pass without=fail from the one judge call, got %+v", out.Row)
	}
	// judge cost folds into the with-leg totals.
	if out.WithTokens != 30 || out.WithSeconds != 2 {
		t.Errorf("judge cost should fold into with-leg totals, got tokens=%d seconds=%v", out.WithTokens, out.WithSeconds)
	}
	if out.WithoutTokens != 5 {
		t.Errorf("without-leg tokens must stay dispatch-only, got %d", out.WithoutTokens)
	}
}

func TestCaseRunner_NoAssertions_JudgeNeverCalled(t *testing.T) {
	called := false
	r := CaseRunner{
		Dispatch: func(_ context.Context, c EvalCase) DispatchResult {
			return DispatchResult{WithOutput: "x", WithoutOutput: "y"}
		},
		Judge: func(_ context.Context, c EvalCase, withOut, withoutOut string) (string, int, float64) {
			called = true
			return "", 0, 0
		},
	}
	c := EvalCase{ID: 1, Prompt: "p", Checks: []EvalCheck{{Type: "no_error"}}}
	r.RunCase(context.Background(), c)
	if called {
		t.Error("judge must not be called for a case with no assertions")
	}
}
