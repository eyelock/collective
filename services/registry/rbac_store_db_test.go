package main

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the permission query. Opt-in: needs a migrated database
// in DEMO_SEED_DSN.
func TestPgxRBACStoreHasPermission_DeactivatedMember(t *testing.T) {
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
		SELECT id, 'rbac-deactivated', 'Deactivated' FROM collectives WHERE slug='c0'
		RETURNING collective_id::text, id::text`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM role_assignments WHERE partner_id=$1`,
			`DELETE FROM partners WHERE id=$1`,
		} {
			if _, err := pool.Exec(ctx, q, partnerID); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})
	if _, err := pool.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
		SELECT $1, id, 'collective', $2, $2 FROM roles WHERE slug='collective.admin' AND collective_id IS NULL`,
		partnerID, collectiveID); err != nil {
		t.Fatalf("assign role: %v", err)
	}

	store := pgxRBACStore{pool: pool}
	for _, step := range []struct {
		name, deactivatedAt string
		want                bool
	}{
		{"active", "NULL", true},
		{"deactivated", "now()", false},
		{"reactivated", "NULL", true},
	} {
		if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at=`+step.deactivatedAt+` WHERE id=$1`, partnerID); err != nil {
			t.Fatalf("%s: %v", step.name, err)
		}
		got, err := store.HasPermission(ctx, collectiveID, partnerID, "collective:admin", ScopeCollective, collectiveID)
		if err != nil || got != step.want {
			t.Errorf("%s: HasPermission = (%v, %v), want %v", step.name, got, err, step.want)
		}
	}
}
