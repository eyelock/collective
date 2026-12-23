package main

import (
	"strings"
	"testing"
)

// cmdChannels with no verb returns a usage error rather than panicking on the
// empty args slice.
func TestCmdChannels_NoArgs(t *testing.T) {
	err := cmdChannels(nil)
	if err == nil {
		t.Fatal("expected a usage error when no verb is given")
	}
	if !strings.Contains(err.Error(), "usage:") {
		t.Fatalf("error should mention usage, got: %v", err)
	}
}
