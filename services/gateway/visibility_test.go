// Shared fake for the ADR-0099 visibility seam. Default: everyone is a full
// Partner and everyone is visible — tests that exercise the guards override.
package main

import "context"

type fakeVisibility struct {
	// standing maps partnerID → standing; absent means "partner".
	standing map[string]string
	// hidden marks "viewer|target" pairs as NOT visible.
	hidden map[string]bool
	err    error
}

func (f *fakeVisibility) VisibleTo(_ context.Context, _, viewerID, targetID string) (bool, error) {
	if f.err != nil {
		return false, f.err
	}
	if viewerID == targetID {
		return true, nil
	}
	return !f.hidden[viewerID+"|"+targetID], nil
}

func (f *fakeVisibility) Standing(_ context.Context, _, partnerID string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	if st, ok := f.standing[partnerID]; ok {
		return st, nil
	}
	return "partner", nil
}
