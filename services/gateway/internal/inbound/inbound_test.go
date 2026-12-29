package inbound

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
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

	out, err = r.ResolveExternalAuthors(context.Background(), "c0", []ExternalAuthorRef{{}, {Address: "U1"}, {IntegrationID: "i1"}})
	if err != nil {
		t.Fatalf("ResolveExternalAuthors(blank ref): %v", err)
	}
	if len(out) != 0 {
		t.Errorf("out = %v, want empty (no integration or no address)", out)
	}
}

// Nobody holds an empty handle, or one delivered through no integration; neither
// reaches the database.
func TestResolvePartnerByChannel_NothingToLookUp(t *testing.T) {
	r := PgxResolver{}
	for _, tc := range []struct {
		address string
		via     Via
	}{
		{"", Via{IntegrationID: "i1"}},
		{"U1", Via{}},
	} {
		got, err := r.ResolvePartnerByChannel(context.Background(), "c0", "slack", tc.address, tc.via)
		if err != nil || got != "" {
			t.Errorf("ResolvePartnerByChannel(%q, %+v) = %q, %v, want nobody", tc.address, tc.via, got, err)
		}
	}
}

// A lookup the database cannot answer credits nobody and says why.
func TestPgxResolver_FailedLookupCreditsNobody(t *testing.T) {
	pool, err := pgxpool.New(context.Background(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	r := PgxResolver{Pool: pool}

	got, err := r.ResolvePartnerByChannel(context.Background(), "c0", "slack", "U1", Via{IntegrationID: "i1"})
	if err == nil || got != "" {
		t.Errorf("ResolvePartnerByChannel = %q, %v, want nobody and an error", got, err)
	}

	ref := ExternalAuthorRef{IntegrationID: "i1", Address: "U1", At: time.Unix(0, 0)}
	out, err := r.ResolveExternalAuthors(context.Background(), "c0", []ExternalAuthorRef{ref, ref, {Address: "U2"}})
	if err == nil || len(out) != 0 {
		t.Errorf("ResolveExternalAuthors = %v, %v, want nobody and an error", out, err)
	}
}
