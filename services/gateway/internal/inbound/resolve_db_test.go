package inbound

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test. Opt-in: needs a migrated, seeded database in DEMO_SEED_DSN.
func TestResolveBindings_OnlyTheDeliveringIntegration(t *testing.T) {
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
		SELECT c.id::text, p.id::text FROM collectives c JOIN partners p ON p.collective_id = c.id
		WHERE c.slug = 'c0' LIMIT 1`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	ref := "db-test-" + uuid.NewString()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	bound, other := uuid.NewString(), uuid.NewString()
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM discussion_bindings WHERE external_ref LIKE $1 || '%'`,
			`DELETE FROM task_bindings WHERE external_ref LIKE $1 || '%'`,
			`DELETE FROM tickets WHERE title = $1`,
			`DELETE FROM integrations WHERE display_name LIKE $1 || '%'`,
		} {
			if _, err := pool.Exec(ctx, q, ref); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})
	for i, id := range []string{bound, other} {
		exec(`INSERT INTO integrations (id, collective_id, owner_scope, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
			VALUES ($1, $2, 'collective', 'slack', '{}', $3, '\x00', '\x00')`, id, collectiveID, ref+string(rune('a'+i)))
	}
	newTicket := func() string {
		id := uuid.NewString()
		exec(`INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id)
			VALUES ($1, $2, $3, 'b', $4, gen_random_uuid())`, id, collectiveID, ref, partnerID)
		return id
	}
	ticket := newTicket()

	r := PgxResolver{Pool: pool}
	// reached lists what a delivery through via resolves to, for each lookup.
	reached := func(via Via) (disc, forum, task string) {
		t.Helper()
		disc, err := r.ResolveDiscussionBindingByExternalRef(ctx, collectiveID, "slack", ref, via)
		if err != nil {
			t.Fatalf("discussion: %v", err)
		}
		forum, _, err = r.ResolveForumBindingByExternalRef(ctx, collectiveID, "slack", ref, via)
		if err != nil {
			t.Fatalf("forum: %v", err)
		}
		task, err = r.ResolveTaskBindingByExternalRef(ctx, collectiveID, "slack", ref, via)
		if err != nil {
			t.Fatalf("task: %v", err)
		}
		return disc, forum, task
	}
	bind := func(integration any) (scopeID string) {
		t.Helper()
		scopeID = uuid.NewString()
		for _, scope := range []string{"discussion", "forum"} {
			exec(`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
				VALUES ($1, $2, $3, 'slack', $4, $5)`, collectiveID, scope, scopeID, ref, integration)
		}
		exec(`INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
			VALUES ($1, $2, 'slack', $3, $4)`, collectiveID, ticket, ref, integration)
		return scopeID
	}
	collectiveVia := func(id string) Via { return Via{IntegrationID: id, CollectiveOwned: true} }

	bind(nil)
	if d, f, k := reached(collectiveVia(bound)); d+f+k != "" {
		t.Errorf("a binding naming no integration was reached: %q %q %q", d, f, k)
	}
	exec(`DELETE FROM discussion_bindings WHERE external_ref = $1`, ref)
	exec(`DELETE FROM task_bindings WHERE external_ref = $1`, ref)

	scopeID := bind(bound)
	if d, f, k := reached(collectiveVia(bound)); d != scopeID || f != scopeID || k != ticket {
		t.Errorf("the delivering integration's bindings: got %q %q %q", d, f, k)
	}
	if d, f, k := reached(collectiveVia(other)); d+f+k != "" {
		t.Errorf("another integration's bindings were reached: %q %q %q", d, f, k)
	}
	// A thread, and a forum's reference, are bound once per adapter and scope type.
	thread := ref + ":1.2"
	exec(`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
		VALUES ($1, 'discussion', gen_random_uuid(), 'slack', $2, $3)`, collectiveID, thread, bound)
	exec(`INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
		VALUES ($1, $2, 'slack', $3, $4)`, collectiveID, newTicket(), thread, bound)
	for _, q := range []struct{ sql, ref string }{
		{`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
		  VALUES ($1, 'forum', gen_random_uuid(), 'slack', $2, $3)`, ref},
		{`INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
		  VALUES ($1, 'discussion', gen_random_uuid(), 'slack', $2, $3)`, thread},
		{`INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
		  VALUES ($1, '` + newTicket() + `', 'slack', $2, $3)`, thread},
	} {
		_, err := pool.Exec(ctx, q.sql, collectiveID, q.ref, other)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
			t.Errorf("a second binding for the reference: got %v, want a unique violation: %s", err, q.sql)
		}
	}
}

// Live-Postgres test, opt-in like the one above: records still waiting for their
// thread may name the same container.
func TestBindings_ShareAContainer(t *testing.T) {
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
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })

	var collectiveID, partnerID string
	if err := tx.QueryRow(ctx, `
		SELECT c.id::text, p.id::text FROM collectives c JOIN partners p ON p.collective_id = c.id
		WHERE c.slug = 'c0' LIMIT 1`).Scan(&collectiveID, &partnerID); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	integration := uuid.NewString()
	if _, err := tx.Exec(ctx, `INSERT INTO integrations (id, collective_id, owner_scope, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, $2, 'collective', 'github', '{}', $3, '\x00', '\x00')`, integration, collectiveID, "container-test-"+integration); err != nil {
		t.Fatalf("integration: %v", err)
	}
	for adapter, container := range map[string]string{
		"slack":              "C0SHARED",
		"email":              "team@example.com",
		"jira":               "PROP",
		"github-issues":      "acme/platform",
		"github-discussions": "acme/platform#DIC_kw-1",
	} {
		for range 2 {
			ticket := uuid.NewString()
			if _, err := tx.Exec(ctx, `INSERT INTO tickets (id, collective_id, title, body, created_by, outbox_id)
				VALUES ($1, $2, 't', 'b', $3, gen_random_uuid())`, ticket, collectiveID, partnerID); err != nil {
				t.Fatalf("ticket: %v", err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO task_bindings (collective_id, ticket_id, adapter_type, external_ref, partner_integration_id)
				VALUES ($1, $2, $3, $4, $5)`, collectiveID, ticket, adapter, container, integration); err != nil {
				t.Fatalf("%s: second ticket on %s refused: %v", adapter, container, err)
			}
			if _, err := tx.Exec(ctx, `INSERT INTO discussion_bindings (collective_id, scope_type, scope_id, adapter_type, external_ref, partner_integration_id)
				VALUES ($1, 'discussion', gen_random_uuid(), $2, $3, $4)`, collectiveID, adapter, container, integration); err != nil {
				t.Fatalf("%s: second discussion on %s refused: %v", adapter, container, err)
			}
		}
	}
}
