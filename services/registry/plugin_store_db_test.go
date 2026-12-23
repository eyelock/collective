package main

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the bundle members query. Opt-in: needs a migrated,
// seeded database in DEMO_SEED_DSN.
func TestPgxPluginStoreGetAgentBundleAgents_WithdrawnAndHidden(t *testing.T) {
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

	var collectiveID, workspaceID, partnerID, pluginID string
	if err := pool.QueryRow(ctx, `
		SELECT c.id::text, w.id::text, p.id::text
		FROM collectives c
		JOIN workspaces w ON w.collective_id = c.id
		JOIN partners p ON p.collective_id = c.id
		WHERE c.slug = 'c0' LIMIT 1`).Scan(&collectiveID, &workspaceID, &partnerID); err != nil {
		t.Fatalf("find workspace: %v", err)
	}
	if err := pool.QueryRow(ctx, `
		INSERT INTO plugins (collective_id, workspace_id, name)
		VALUES ($1, $2, 'db-test-bundle-members') RETURNING id::text`,
		collectiveID, workspaceID).Scan(&pluginID); err != nil {
		t.Fatalf("insert plugin: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agents WHERE plugin_id = $1`,
			`DELETE FROM plugins WHERE id = $1`,
		} {
			if _, err := pool.Exec(ctx, q, pluginID); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})

	ids := map[string]string{}
	for _, name := range []string{"self", "kept", "hidden", "withdrawn"} {
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
			  system_prompt, response_field, runtime_url, plugin_id, hidden_at, withdrawn_at)
			SELECT collective_id, id, $4::uuid, 'db-test-bundle-' || $2::text, 'assistant', 'p', 'r', 'http://x', $3,
			  CASE WHEN $2 = 'hidden' THEN now() END, CASE WHEN $2 = 'withdrawn' THEN now() END
			FROM workspaces WHERE id = $1 RETURNING id::text`,
			workspaceID, name, pluginID, partnerID).Scan(&id); err != nil {
			t.Fatalf("insert agent %s: %v", name, err)
		}
		ids[name] = id
	}

	got, err := pgxPluginStore{pool: pool}.GetAgentBundleAgents(ctx, ids["self"])
	if err != nil {
		t.Fatalf("GetAgentBundleAgents: %v", err)
	}
	hidden := map[string]bool{}
	for _, a := range got {
		hidden[a.ID] = a.HiddenAt != ""
	}
	if len(got) != 2 {
		t.Errorf("want the kept and hidden agents, got %d: %+v", len(got), got)
	}
	if h, ok := hidden[ids["kept"]]; !ok || h {
		t.Errorf("kept agent: listed=%v marked hidden=%v", ok, h)
	}
	if h, ok := hidden[ids["hidden"]]; !ok || !h {
		t.Errorf("hidden agent: listed=%v marked hidden=%v", ok, h)
	}
}
