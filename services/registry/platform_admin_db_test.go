package main

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The only active platform model admin can be neither deactivated nor purged.
// Opt-in: needs a migrated, seeded database in DEMO_SEED_DSN.
func TestOffboard_KeepsOneActivePlatformModelAdmin(t *testing.T) {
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
	db := pgxPartnerDB{pool: pool}

	// Set every existing holder aside for the length of the test.
	var others []string
	if err := pool.QueryRow(ctx, `
		WITH set_aside AS (
			UPDATE partners p SET deactivated_at = now()
			FROM platform_model_admins a
			WHERE p.id = a.partner_id AND p.deactivated_at IS NULL
			RETURNING p.id::text AS id)
		SELECT COALESCE(array_agg(id), '{}') FROM set_aside`).Scan(&others); err != nil {
		t.Fatalf("set aside: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at = NULL WHERE id::text = ANY($1)`, others); err != nil {
			t.Errorf("restore: %v", err)
		}
	})

	var collectiveID, partnerID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO partners (collective_id, username, display_name)
		SELECT id, 'pma-only', 'Only' FROM collectives WHERE slug='c0'
		RETURNING collective_id::text, id::text`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id=$1`, partnerID); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	if _, err := pool.Exec(ctx, `INSERT INTO platform_model_admins (collective_id, partner_id, granted_by) VALUES ($1,$2,'test')`, collectiveID, partnerID); err != nil {
		t.Fatalf("grant: %v", err)
	}

	if err := db.DeactivateMember(ctx, collectiveID, partnerID, partnerID); !errors.Is(err, errLastPlatformAdmin) {
		t.Errorf("deactivate: err = %v, want errLastPlatformAdmin", err)
	}
	if err := db.PurgeMember(ctx, collectiveID, partnerID); !errors.Is(err, errLastPlatformAdmin) {
		t.Errorf("purge: err = %v, want errLastPlatformAdmin", err)
	}
	var active bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partners WHERE id=$1 AND deactivated_at IS NULL)`, partnerID).Scan(&active); err != nil || !active {
		t.Errorf("account: active = %v, err = %v, want it unchanged", active, err)
	}
}
