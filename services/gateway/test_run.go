// The test mark (ADR-0177 §4). A test run asks an agent on its real path, as the
// member who runs it. The eval worker marks the context of each dispatch; the
// key is private to this package and nothing reads it from a request, so no
// header or body field can set it. The mark carries who pays for the run
// (ADR-0177 §8), which decides whose key pays the vendor and whom the usage
// record names.
package main

import "context"

type testRunKey struct{}

// withTestRun marks ctx as a test of the agent, paid for by payer. A run
// queued before runs stored a payer has none, and is the member's.
func withTestRun(ctx context.Context, payer string) context.Context {
	if payer == "" {
		payer = payerMember
	}
	return context.WithValue(ctx, testRunKey{}, payer)
}

// isTestRun reports whether ctx carries the test mark.
func isTestRun(ctx context.Context) bool {
	return testRunPayer(ctx) != ""
}

// testRunPayer is who pays for the test ctx belongs to; empty outside a test.
func testRunPayer(ctx context.Context) string {
	payer, _ := ctx.Value(testRunKey{}).(string)
	return payer
}
