package main

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the deactivation read. Opt-in: needs a migrated database
// in DEMO_SEED_DSN.
func TestPgxVisibilityDBDeactivated(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	var collectiveID, partnerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO partners (collective_id, username, display_name)
		SELECT id, 'visibility-deactivated', 'Deactivated' FROM collectives WHERE slug='c0'
		RETURNING collective_id::text, id::text`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id=$1`, partnerID); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	store := pgxVisibilityDB{pool: pool}
	for _, step := range []struct {
		name, deactivatedAt string
		want                bool
	}{
		{"active", "NULL", false},
		{"deactivated", "now()", true},
		{"reactivated", "NULL", false},
	} {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at=`+step.deactivatedAt+` WHERE id=$1`, partnerID); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got, err := store.Deactivated(ctx, collectiveID, partnerID)
		if err != nil || got != step.want {
			t.Errorf("%s: Deactivated = (%v, %v), want %v", step.name, got, err, step.want)
		}
	}
}
