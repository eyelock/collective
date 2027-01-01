// The test mark (ADR-0177 §4). A test run asks an agent on its real path, as the
// member who runs it. The eval worker marks the context of each dispatch; the
// key is private to this package and nothing reads it from a request, so no
// header or body field can set it. The mark carries who pays for the run
// (ADR-0177 §8), which decides whose key pays the vendor and whom the usage
// record names.
package main

import "context"

type testRunKey struct{}

// testRun is the mark of one dispatch of a run.
type testRun struct {
	payer string
	// runID is the eval run the dispatch belongs to.
	runID string
	// recorded counts the calls the dispatch puts in the usage ledger.
	recorded int
	// saw is what the answer was made from; nil when the dispatch reached
	// neither a model of the gateway's nor the Partner's own runtime.
	saw *agentAnsweredWith
}

// testRunSaw notes what a test's answer is made from; nothing outside one.
func testRunSaw(ctx context.Context, prompt string, resolved *resolvedLLM) {
	if mark, ok := ctx.Value(testRunKey{}).(*testRun); ok {
		mark.saw = &agentAnsweredWith{Prompt: prompt, Model: pricedModel{Vendor: resolved.Vendor, Model: resolved.Model}}
	}
}

// testRunSawRuntime notes that the Partner's own runtime answered a test.
func testRunSawRuntime(ctx context.Context, prompt string) {
	if mark, ok := ctx.Value(testRunKey{}).(*testRun); ok {
		mark.saw = &agentAnsweredWith{Prompt: prompt, Runtime: true}
	}
}

// withTestRun marks ctx as a test of the agent, paid for by payer. A run
// queued before runs stored a payer has none, and is the member's.
func withTestRun(ctx context.Context, payer string) context.Context {
	return withEvalRun(ctx, payer, &testRun{})
}

// withEvalRun is withTestRun for a dispatch of the run mark names.
func withEvalRun(ctx context.Context, payer string, mark *testRun) context.Context {
	if payer == "" {
		payer = payerMember
	}
	mark.payer = payer
	return context.WithValue(ctx, testRunKey{}, mark)
}

// isTestRun reports whether ctx carries the test mark.
func isTestRun(ctx context.Context) bool {
	return testRunPayer(ctx) != ""
}

// testRunPayer is who pays for the test ctx belongs to; empty outside a test.
func testRunPayer(ctx context.Context) string {
	if mark, ok := ctx.Value(testRunKey{}).(*testRun); ok {
		return mark.payer
	}
	return ""
}

// testRunID is the eval run of the test ctx belongs to; empty outside a test.
func testRunID(ctx context.Context) string {
	if mark, ok := ctx.Value(testRunKey{}).(*testRun); ok {
		return mark.runID
	}
	return ""
}

// testRunRecorded is called for each ledger row a test writes; nil outside one.
func testRunRecorded(ctx context.Context) func() {
	mark, ok := ctx.Value(testRunKey{}).(*testRun)
	if !ok {
		return nil
	}
	return func() { mark.recorded++ }
}
