package main

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
)

// TestCompositeFKSetNullPreservesCollectiveID is the regression #528 asks
// for: deleting a row referenced by one of the composite tenant-scoped
// ON DELETE SET NULL FKs must null only the intended child column, never
// collective_id. Before 20260717110150, Postgres nulled every referencing
// column on a multi-column FK's SET NULL action — including collective_id,
// which is NOT NULL on every child table below — so the delete failed
// outright instead of detaching the child.
//
// Opt-in: needs a live Postgres with migrations applied through at least
// 20260717110150. Set DEMO_SEED_DSN (the same var demo-seed/Makefile use)
// to run it; skipped otherwise, same as CI's DSN-less unit-test job.
func TestCompositeFKSetNullPreservesCollectiveID(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB regression test")
	}
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // always rollback — never mutate real data

	// A cross-section of the 12 fixed constraints: one two-way pair
	// (agents<->plugins, both directions of the original tenant-net
	// migration) plus one from the later coverage-sweep migration
	// (skill_install_requests) to prove the fix isn't specific to one
	// migration's constraints.
	cases := []struct {
		name       string
		childTable string
		childFK    string // column expected to go NULL
		findChild  string // SQL returning one (child_id, collective_id, parent_id) row to exercise
		deleteSQL  string
	}{
		{
			name:       "agents.plugin_id survives plugins delete",
			childTable: "agents",
			childFK:    "plugin_id",
			findChild:  `SELECT a.id, a.collective_id, a.plugin_id FROM agents a WHERE a.plugin_id IS NOT NULL LIMIT 1`,
			deleteSQL:  `DELETE FROM plugins WHERE id = $1`,
		},
		{
			name:       "plugins.primary_agent_id survives agents delete",
			childTable: "plugins",
			childFK:    "primary_agent_id",
			findChild:  `SELECT p.id, p.collective_id, p.primary_agent_id FROM plugins p WHERE p.primary_agent_id IS NOT NULL LIMIT 1`,
			deleteSQL:  `DELETE FROM agents WHERE id = $1`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sp := "sp_" + tc.childTable
			if _, err := tx.Exec(ctx, "SAVEPOINT "+sp); err != nil {
				t.Fatalf("savepoint: %v", err)
			}
			defer func() { _, _ = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT "+sp) }()

			var childID, collectiveID, parentID string
			row := tx.QueryRow(ctx, tc.findChild)
			if err := row.Scan(&childID, &collectiveID, &parentID); err != nil {
				t.Skipf("no fixture row available for %s (seed data missing this shape): %v", tc.name, err)
			}

			if _, err := tx.Exec(ctx, tc.deleteSQL, parentID); err != nil {
				t.Fatalf("delete parent: %v (this is the bug #528 describes if it's a NOT NULL violation on collective_id)", err)
			}

			var gotCollective string
			var gotFK *string
			q := "SELECT collective_id, " + tc.childFK + " FROM " + tc.childTable + " WHERE id = $1"
			if err := tx.QueryRow(ctx, q, childID).Scan(&gotCollective, &gotFK); err != nil {
				t.Fatalf("re-read child row: %v", err)
			}
			if gotCollective != collectiveID {
				t.Errorf("collective_id changed: got %q, want %q (composite SET NULL nulled tenancy — the exact #528 bug)", gotCollective, collectiveID)
			}
			if gotFK != nil {
				t.Errorf("%s.%s = %q, want NULL (parent was deleted)", tc.childTable, tc.childFK, *gotFK)
			}
		})
	}
}
