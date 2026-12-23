// transitions_wrapper.go — rungSupersededError is called directly (with a
// collective UUID + rung kind/id) from handlers_tickets.go, and (via
// out-of-package adapters) internal/review and internal/consultancy — every
// real path that gates or logs a collaboration-depth change, not just the
// transitions read (handlers_transitions.go, moved to internal/transitions).
// Kept as a thin forwarding wrapper, built fresh per call from *server's own
// fields, so those call sites don't need touching: the actual logic now
// lives in and is owned by internal/transitions.
//
// transitionInsert/transitionsStore/TransitionView are type aliases for the
// moved package's exported Insert/Store/TransitionView — handlers_tickets.go
// and cross-domain test files (transitions_test.go, which still constructs
// review/consultancy scenarios against a raw *server) construct/consume
// these directly (with the s.transitions field) and didn't need touching.
package main

import (
	"context"

	"github.com/eyelock/collective/services/gateway/internal/transitions"
)

type transitionInsert = transitions.Insert
type transitionsStore = transitions.Store
type TransitionView = transitions.TransitionView

func (s *server) transitionsDeps() *transitions.Deps {
	return &transitions.Deps{Store: s.transitions, Parties: s.parties, Collectives: s.collectives, Logger: s.logger}
}

func (s *server) rungSupersededError(ctx context.Context, collectiveID, kind, id string) (bool, string, error) {
	return s.transitionsDeps().RungSupersededError(ctx, collectiveID, kind, id)
}

// nullIfEmpty/nullUUIDIfEmpty duplicate internal/transitions' unexported
// helpers of the same name — no production caller remains in package main
// now that review and consultancy have both moved (each keeps its own local
// copy); kept for transitions_wrapper_test.go's coverage of the "" → SQL NULL
// mapping until ticket_store.go (still flat, ADR-0179 slice 6) needs one of
// its own, at which point these can be deleted outright.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullUUIDIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
