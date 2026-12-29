package main

import (
	"context"
	"testing"
	"time"
)

// Live-Postgres test: a run a gateway lost is recorded once, and a run that may
// still be under way is left alone. Opt-in: needs a migrated, seeded database in
// DEMO_SEED_DSN.
func TestSweepLostApprovals(t *testing.T) {
	g := newGateDB(t)
	ctx := context.Background()
	claim := func(age time.Duration) string {
		t.Helper()
		id := g.park(t)
		if n, err := g.s.pending.Claim(ctx, g.cid, id, g.owner); err != nil || n != 1 {
			t.Fatalf("claim = %d, %v", n, err)
		}
		if _, err := g.pool.Exec(ctx, `UPDATE pending_interactions
			SET decided_at = now() - make_interval(secs => $1) WHERE id = $2`, age.Seconds(), id); err != nil {
			t.Fatalf("age the claim: %v", err)
		}
		return id
	}
	lost := claim(approvalRunLostAfter + time.Minute)
	running := claim(approvalRunLostAfter - time.Minute)

	for range 2 {
		if err := g.s.sweepLostApprovals(ctx); err != nil {
			t.Fatalf("sweep: %v", err)
		}
	}

	if n := g.outcomes(t, lost); n != 1 {
		t.Errorf("lost run has %d outcomes, want 1", n)
	}
	if n := g.count(t, `SELECT count(*) FROM outbox_events o JOIN pending_interactions p ON p.result_outbox_id = o.id
		WHERE p.id = $1 AND o.payload->>'status' = 'cancelled' AND o.payload->>'caller_partner' = $2`, lost, g.caller); n != 1 {
		t.Errorf("lost run: %d cancelled records for the caller, want 1", n)
	}
	if n := g.outcomes(t, running); n != 0 {
		t.Errorf("running run has %d outcomes, want none", n)
	}
	if n := g.usageRows(t); n != 0 {
		t.Errorf("usage rows = %d, want none for a lost run", n)
	}
}
