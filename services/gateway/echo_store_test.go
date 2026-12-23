package main

import "context"

// fakeEchoStore is a test seam matching echo.Store — kept in package main
// because spine_writers_wrapper_test.go (the `spine_writers` domain, already
// moved) still constructs a raw &server{...} wiring it directly. The
// bindings-domain tests that used to live in this file (echo-suppression
// recording for the Slack/GitHub mirrors) moved to internal/bindings
// (fanout_test.go) with the rest of that domain, ADR-0179 Tier 2 slice 9.
type fakeEchoStore struct {
	recorded []struct{ collectiveID, adapterType, externalRef, spineID string }
	isEcho   bool
	echoErr  error
}

func (f *fakeEchoStore) RecordOutbound(_ context.Context, collectiveID, adapterType, externalRef, spineID string) error {
	f.recorded = append(f.recorded, struct{ collectiveID, adapterType, externalRef, spineID string }{
		collectiveID, adapterType, externalRef, spineID,
	})
	return nil
}
func (f *fakeEchoStore) IsOutboundEcho(_ context.Context, _, _, _ string) (bool, error) {
	return f.isEcho, f.echoErr
}
