// transitions_wrapper_test.go — unit coverage for transitions_wrapper.go's
// composition-root glue: transitionsDeps() wiring, rungSupersededError
// forwarding, and the nullIfEmpty/nullUUIDIfEmpty helpers duplicated in
// package main for review_store.go/consultancy_store.go's own "" → SQL NULL
// mapping. No test file previously existed for this wrapper.
package main

import (
	"context"
	"testing"

	"github.com/eyelock/collective/services/gateway/internal/transitions"
)

func TestTransitionsDeps_Wiring(t *testing.T) {
	ts := &fakeTransitionsStore{}
	srv := &server{logger: discardLogger(), collectives: happyResolver(), transitions: ts}
	deps := srv.transitionsDeps()

	if deps.Store != ts {
		t.Error("Deps.Store must be the server's transitions store")
	}
	if deps.Collectives == nil {
		t.Error("Deps.Collectives must be wired")
	}
	if deps.Logger == nil {
		t.Error("Deps.Logger must be wired")
	}
}

func TestRungSupersededError_Forwards(t *testing.T) {
	edge := transitions.TransitionView{FromKind: "review", FromID: vUUID, ToKind: "consultancy", ToID: "eng-1"}
	ts := &fakeTransitionsStore{outgoing: edge, outgoingOK: true}
	srv := &server{logger: discardLogger(), collectives: happyResolver(), transitions: ts}

	superseded, reason, err := srv.rungSupersededError(context.Background(), "c-uuid", "review", vUUID)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if !superseded {
		t.Fatal("expected superseded = true")
	}
	if reason == "" {
		t.Error("expected a non-empty reason naming the superseding rung")
	}
}

func TestNullIfEmpty(t *testing.T) {
	if got := nullIfEmpty(""); got != nil {
		t.Errorf("nullIfEmpty(\"\") = %v, want nil", got)
	}
	if got := nullIfEmpty("x"); got != "x" {
		t.Errorf("nullIfEmpty(x) = %v, want x", got)
	}
}

func TestNullUUIDIfEmpty(t *testing.T) {
	if got := nullUUIDIfEmpty(""); got != nil {
		t.Errorf("nullUUIDIfEmpty(\"\") = %v, want nil", got)
	}
	if got := nullUUIDIfEmpty(vUUID); got != vUUID {
		t.Errorf("nullUUIDIfEmpty(vUUID) = %v, want %v", got, vUUID)
	}
}
