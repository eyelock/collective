// The test mark (ADR-0177 §4). A test run asks an agent on its real path, as the
// member who runs it. The eval worker marks the context of each dispatch; the
// key is private to this package and nothing reads it from a request, so no
// header or body field can set it.
package main

import "context"

type testRunKey struct{}

// withTestRun marks ctx as a test of the agent.
func withTestRun(ctx context.Context) context.Context {
	return context.WithValue(ctx, testRunKey{}, true)
}

// isTestRun reports whether ctx carries the test mark.
func isTestRun(ctx context.Context) bool {
	marked, _ := ctx.Value(testRunKey{}).(bool)
	return marked
}
