package main

import "testing"

// The Go 1.22+ ServeMux panics at registration time on ambiguous patterns —
// a boot-only failure that CI's request-level tests never exercise (the
// /network/{edge_id} vs /network/cards/{id} conflict shipped green). Building
// the full mux here turns any future conflict into a unit-test failure.
func TestRoutesRegisterWithoutConflict(t *testing.T) {
	srv := &server{}
	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("route registration panicked: %v", r)
		}
	}()
	if srv.routes("") == nil {
		t.Fatal("routes returned nil mux")
	}
}
