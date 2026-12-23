package inbound

import (
	"context"
	"testing"
)

func TestPgxEventLog_ImplementsEventLog(t *testing.T) {
	var _ EventLog = PgxEventLog{}
}

func TestResolveExternalAuthors_EmptyRefsShortCircuits(t *testing.T) {
	// No Pool set — a real query would panic on a nil pool. Asserts the
	// empty/blank-filtering short-circuits never reach the DB.
	r := PgxResolver{}
	out, err := r.ResolveExternalAuthors(context.Background(), "c0", nil)
	if err != nil {
		t.Fatalf("ResolveExternalAuthors(nil refs): %v", err)
	}
	if len(out) != 0 {
		t.Errorf("out = %v, want empty", out)
	}

	out, err = r.ResolveExternalAuthors(context.Background(), "c0", []ExternalAuthorRef{{Adapter: "", Address: ""}})
	if err != nil {
		t.Fatalf("ResolveExternalAuthors(blank ref): %v", err)
	}
	if len(out) != 0 {
		t.Errorf("out = %v, want empty (blank adapter/address filtered)", out)
	}
}
