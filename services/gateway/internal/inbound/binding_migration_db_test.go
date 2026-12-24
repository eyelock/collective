package inbound

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test, opt-in like TestResolveBindings_OnlyTheDeliveringIntegration.
// Everything, including dropping the indexes, happens in a transaction that is
// rolled back.
func TestBindingReferenceMigration_KeepsTheBindingThatCanDeliver(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	migration, err := os.ReadFile("../../../../tools/migrate/migrations/20261223190000_binding_external_ref_unique.sql")
	if err != nil {
		t.Fatalf("read migration: %v", err)
	}
	up, _, found := strings.Cut(string(migration), "-- +goose Down")
	if !found {
		t.Fatal("migration has no Down marker")
	}

	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })

	var collectiveID, partnerID, workspaceID string
	if err := tx.QueryRow(ctx, `
		SELECT c.id::text, p.id::text, w.id::text FROM collectives c
		JOIN partners p ON p.collective_id = c.id
		JOIN workspaces w ON w.collective_id = c.id
		WHERE c.slug = 'c0' LIMIT 1`).Scan(&collectiveID, &partnerID, &workspaceID); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := tx.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`DROP INDEX discussion_bindings_external_ref_key`)
	exec(`DROP INDEX task_bindings_external_ref_key`)

	ref := "migration-test-" + uuid.NewString()
	otherKind, personal, shared := uuid.NewString(), uuid.NewString(), uuid.NewString()
	integration := `INSERT INTO integrations (id, collective_id, owner_scope, partner_id, workspace_id, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, $2, $3, $4, $5, $6, '{}', $7, '\x00', '\x00')`
	exec(integration, otherKind, collectiveID, "collective", nil, nil, "github", ref+"a")
	exec(integration, personal, collectiveID, "partner", partnerID, workspaceID, "slack", ref+"b")
	exec(integration, shared, collectiveID, "collective", nil, nil, "slack", ref+"c")

	// Oldest first: the other kind, then the personal one, then the collective's.
	// Task bindings name one thread, so only one of them may stay.
	thread := ref + ":1.2"
	var tickets [3]string
	for i, id := range []string{otherKind, personal, shared} {
		exec(`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id, created_at)
			VALUES ($1, 'forum', gen_random_uuid(), 'slack', $2, $3, now() - make_interval(hours => $4))`, collectiveID, ref, id, 3-i)
		tickets[i] = uuid.NewString()
		exec(`INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id)
			VALUES ($1, $2, $3, 'b', $4, gen_random_uuid())`, tickets[i], collectiveID, ref, partnerID)
		exec(`INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id, created_at)
			VALUES ($1, $2, 'slack', $3, $4, now() - make_interval(hours => $5))`, collectiveID, tickets[i], thread, id, 3-i)
	}

	// Two records waiting on one container: both are kept.
	container := "acme/" + uuid.NewString()
	for i := range 2 {
		exec(`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
			VALUES ($1, 'discussion', gen_random_uuid(), 'github-issues', $2, $3)`, collectiveID, container, otherKind)
		exec(`INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
			VALUES ($1, $2, 'github-issues', $3, $4)`, collectiveID, tickets[i], container, otherKind)
	}

	exec(up)

	for _, table := range []string{"discussion_bindings", "task_bindings"} {
		var waiting int
		if err := tx.QueryRow(ctx, `SELECT count(partner_integration_id) FROM `+table+` WHERE external_ref = $1`, container).Scan(&waiting); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if waiting != 2 {
			t.Errorf("%s: %d bindings left waiting on the container, want 2", table, waiting)
		}
	}

	for _, table := range []string{"discussion_bindings", "task_bindings"} {
		var named, unnamed int
		var winner string
		want := ref
		if table == "task_bindings" {
			want = thread
		}
		if err := tx.QueryRow(ctx, `SELECT count(partner_integration_id), count(*) - count(partner_integration_id),
			coalesce(max(partner_integration_id::text), '') FROM `+table+` WHERE external_ref = $1`, want).
			Scan(&named, &unnamed, &winner); err != nil {
			t.Fatalf("%s: %v", table, err)
		}
		if named != 1 || winner != shared {
			t.Errorf("%s: %d bindings name an integration (%s), want only the collective's %s", table, named, winner, shared)
		}
		if unnamed != 1 {
			t.Errorf("%s: %d bindings kept without an integration, want the other-kind one", table, unnamed)
		}
	}
}
