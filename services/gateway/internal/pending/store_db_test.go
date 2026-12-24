package pending

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of Park's owner check. Opt-in: needs a migrated, seeded
// database in DEMO_SEED_DSN.
func TestPgxStore_ParkRefusesDeactivatedOwner(t *testing.T) {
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

	var collectiveID, ownerID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM collectives WHERE slug = 'c0'`).Scan(&collectiveID); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO partners (collective_id, username, display_name, deactivated_at)
		VALUES ($1, 'pending-deactivated', 'Deactivated', now()) RETURNING id::text`,
		collectiveID).Scan(&ownerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id = $1`, ownerID); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})

	id := uuid.New().String()
	err = PgxStore{Pool: pool}.Park(ctx, InteractionInsert{ID: id, CollectiveID: collectiveID, OwnerPartner: ownerID}, nil)
	if !errors.Is(err, ErrOwnerDeactivated) {
		t.Fatalf("Park = %v, want ErrOwnerDeactivated", err)
	}
}
