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

// Live-Postgres test of what DeleteAgent refuses. Opt-in: needs a migrated,
// seeded database in DEMO_SEED_DSN.
func TestPgxWorkspaceStoreDeleteAgent(t *testing.T) {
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
	name := "db-agent-del-" + strconv.FormatInt(time.Now().UnixNano(), 36)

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
	agent := one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
		  system_prompt, response_field, runtime_url)
		VALUES ($1, $2, $3, $4, 'assistant', 'p', 'r', 'http://x') RETURNING id::text`, cid, ws, partner, name)
	t.Cleanup(func() {
		exec(`DELETE FROM questions WHERE agent_id = $1`, agent)
		exec(`UPDATE schedule_settings SET confirmation_mode = 'human', agent_id = NULL WHERE agent_id = $1`, agent)
		exec(`DELETE FROM agents WHERE id = $1`, agent)
		exec(`DELETE FROM workspaces WHERE id = $1`, ws)
	})
	exec(`INSERT INTO questions (collective_id, outbox_id, asker_partner, target_partner, agent_id, question)
		VALUES ($1, gen_random_uuid(), $2, $2, $3, 'q')`, cid, partner, agent)

	if _, err := store.DeleteAgent(ctx, cid, agent); !errors.Is(err, errAgentInUse) {
		t.Fatalf("delete of an agent with a question = %v; want errAgentInUse", err)
	}
	if n := one(`SELECT count(*)::text FROM questions WHERE agent_id = $1`, agent); n != "1" {
		t.Errorf("questions after a refused delete = %s; want 1", n)
	}

	exec(`DELETE FROM questions WHERE agent_id = $1`, agent)
	exec(`INSERT INTO schedule_settings (collective_id, partner_id, confirmation_mode, agent_id)
		VALUES ($1, $2, 'agent', $3)
		ON CONFLICT (collective_id, partner_id) DO UPDATE
		  SET confirmation_mode = 'agent', agent_id = EXCLUDED.agent_id`, cid, partner, agent)
	if _, err := store.DeleteAgent(ctx, cid, agent); !errors.Is(err, errAgentIsFrontDesk) {
		t.Fatalf("delete of a scheduling front desk = %v; want errAgentIsFrontDesk", err)
	}
	// What switching the confirmation mode writes.
	exec(`UPDATE schedule_settings SET confirmation_mode = 'human', agent_id = NULL
		WHERE collective_id = $1 AND partner_id = $2`, cid, partner)
	if removed, err := store.DeleteAgent(ctx, cid, agent); err != nil || removed != 1 {
		t.Fatalf("delete of an agent without history = %d, %v; want 1, nil", removed, err)
	}
}
