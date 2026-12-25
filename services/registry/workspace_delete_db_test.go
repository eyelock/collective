package main

import (
	"context"
	"errors"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of what DeleteWorkspace refuses. Opt-in: needs a migrated,
// seeded database in DEMO_SEED_DSN.
func TestPgxWorkspaceStoreDeleteWorkspace(t *testing.T) {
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
	store := pgxWorkspaceStore{pool: pool}
	name := "db-del-" + strconv.FormatInt(time.Now().UnixNano(), 36)

	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	cid := one(`SELECT id::text FROM collectives WHERE slug = 'c0'`)
	partner := one(`SELECT id::text FROM partners WHERE collective_id = $1 LIMIT 1`, cid)
	ws := one(`INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $2) RETURNING id::text`, cid, name)
	t.Cleanup(func() {
		exec(`DELETE FROM agents WHERE workspace_id = $1`, ws)
		exec(`DELETE FROM role_assignments WHERE scope_type = 'workspace' AND scope_id = $1`, ws)
		exec(`DELETE FROM workspaces WHERE id = $1`, ws)
	})
	exec(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
		  system_prompt, response_field, runtime_url)
		VALUES ($1, $2, $3, $4, 'assistant', 'p', 'r', 'http://x')`, cid, ws, partner, name)
	exec(`INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES ($1, (SELECT id FROM roles WHERE slug = 'workspace.owner' AND collective_id IS NULL),
		  'workspace', $2, $3, $1)`, partner, ws, cid)

	var inUse *workspaceInUseError
	if err := store.DeleteWorkspace(ctx, ws); !errors.As(err, &inUse) || inUse.table != "agents" {
		t.Fatalf("delete with an agent = %v; want in use by agents", err)
	}
	if n := one(`SELECT count(*)::text FROM role_assignments WHERE scope_type = 'workspace' AND scope_id = $1`, ws); n != "1" {
		t.Errorf("role assignments after a refused delete = %s; want 1", n)
	}

	exec(`DELETE FROM agents WHERE workspace_id = $1`, ws)
	if err := store.DeleteWorkspace(ctx, ws); err != nil {
		t.Fatalf("delete of an empty workspace: %v", err)
	}
	if n := one(`SELECT count(*)::text FROM workspaces WHERE id = $1`, ws); n != "0" {
		t.Errorf("workspace rows after delete = %s; want 0", n)
	}
}
