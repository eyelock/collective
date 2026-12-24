package bindings

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the paused mark on both binding lists. Opt-in: needs a
// migrated, seeded database in DEMO_SEED_DSN.
func TestPgxStore_PausedBindings(t *testing.T) {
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

	var collectiveID, workspaceID string
	if err := pool.QueryRow(ctx, `
		SELECT c.id::text, w.id::text FROM collectives c JOIN workspaces w ON w.collective_id = c.id
		WHERE c.slug = 'c0' LIMIT 1`).Scan(&collectiveID, &workspaceID); err != nil {
		t.Fatalf("find workspace: %v", err)
	}
	scopeID, ticketID := uuid.NewString(), uuid.NewString()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	insert := func(sql string, args ...any) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("insert: %v", err)
		}
		return id
	}
	partnerID := insert(`INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, 'bindings-paused', 'Paused') RETURNING id::text`, collectiveID)
	t.Cleanup(func() { exec(`DELETE FROM partners WHERE id = $1`, partnerID) })
	// The rows are only read back, so their credentials are never decrypted.
	personal := insert(`INSERT INTO integrations
		(collective_id, owner_scope, partner_id, workspace_id, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, 'partner', $2, $3, 'slack', '{discuss}', 'db-test-paused-personal', '\x00', '\x00') RETURNING id::text`,
		collectiveID, partnerID, workspaceID)
	shared := insert(`INSERT INTO integrations
		(collective_id, owner_scope, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, 'collective', 'slack', '{discuss}', 'db-test-paused-shared', '\x00', '\x00') RETURNING id::text`,
		collectiveID)
	t.Cleanup(func() { exec(`DELETE FROM integrations WHERE id IN ($1, $2)`, personal, shared) })
	exec(`INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id)
		VALUES ($1, $2, 'db-test-paused', 'b', $3, gen_random_uuid())`, ticketID, collectiveID, partnerID)
	t.Cleanup(func() { exec(`DELETE FROM tickets WHERE id = $1`, ticketID) })
	t.Cleanup(func() { exec(`DELETE FROM discussion_bindings WHERE scope_id = $1`, scopeID) })
	t.Cleanup(func() { exec(`DELETE FROM task_bindings WHERE ticket_id = $1`, ticketID) })

	store := PgxStore{Pool: pool}
	bind := func(integrationID string) {
		t.Helper()
		if _, err := store.CreateDiscussionBinding(ctx, collectiveID, "forum", scopeID, "slack", "C-"+scopeID, false, &integrationID, nil, false); err != nil {
			t.Fatalf("forum binding: %v", err)
		}
		if _, err := store.CreateTaskBinding(ctx, collectiveID, ticketID, "github-issues", "o/r/"+ticketID, false, &integrationID, nil, false); err != nil {
			t.Fatalf("ticket binding: %v", err)
		}
	}
	check := func(step string, want bool) {
		t.Helper()
		forum, err := store.ListDiscussionBindings(ctx, collectiveID, "forum", scopeID)
		if err != nil || len(forum) != 1 || forum[0].Paused != want {
			t.Errorf("%s: forum bindings = %+v (err %v), want paused=%v", step, forum, err, want)
		}
		ticket, err := store.ListTaskBindings(ctx, collectiveID, ticketID)
		if err != nil || len(ticket) != 1 || ticket[0].Paused != want {
			t.Errorf("%s: ticket bindings = %+v (err %v), want paused=%v", step, ticket, err, want)
		}
	}
	deactivate := func(at string) { exec(`UPDATE partners SET deactivated_at=`+at+` WHERE id=$1`, partnerID) }

	bind(personal)
	check("active", false)
	deactivate("now()")
	check("deactivated", true)
	deactivate("NULL")
	check("reactivated", false)
	deactivate("now()")
	bind(shared)
	check("replaced", false)
}
