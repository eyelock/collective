package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test: a run loads only usable skills from the agent's own
// workspace. Opt-in: needs a migrated, seeded database in DEMO_SEED_DSN.
func TestPgxSkillRuntimeStore_OwnWorkspaceUsableSkillsOnly(t *testing.T) {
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
	// Everything is written in a transaction that is never committed.
	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)

	var cid, partner string
	if err := tx.QueryRow(ctx, `SELECT collective_id::text, id::text FROM partners LIMIT 1`).Scan(&cid, &partner); err != nil {
		t.Fatalf("find partner: %v", err)
	}
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := tx.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	workspace := func(name string) string {
		return one(`INSERT INTO workspaces (collective_id, slug, display_name)
			VALUES ($1, $2, $2) RETURNING id::text`, cid, "db-run-"+name+"-"+stamp)
	}
	mine, theirs := workspace("mine"), workspace("theirs")
	agentID := one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
		  system_prompt, response_field, runtime_url)
		VALUES ($1, $2, $3, $4, 'assistant', 'p', 'r', 'http://x') RETURNING id::text`,
		cid, mine, partner, "db-run-"+stamp)
	for name, s := range map[string]struct{ ws, status string }{
		"own": {mine, "native"}, "foreign": {theirs, "native"}, "rejected": {mine, "rejected"},
	} {
		// A skill and its live version, in one statement (ADR-0186).
		id := one(`WITH s AS (
			INSERT INTO skills (collective_id, workspace_id, name, body_encrypted, body_iv, import_status, live_version_id)
			VALUES ($1, $2, $3, 'x', 'x', $4, gen_random_uuid()) RETURNING id, live_version_id)
			INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, body_encrypted, body_iv, content_hash)
			SELECT live_version_id, id, $1, 1, $3, 'x', 'x', 'x' FROM s RETURNING skill_id::text`, cid, s.ws, name, s.status)
		one(`INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled)
			VALUES ($1, $2, $3, true) RETURNING skill_id::text`, cid, agentID, id)
	}

	store := pgxSkillRuntimeStore{pool: tx}
	full, err := store.EnabledSkillsForAgent(ctx, agentID)
	if err != nil || len(full) != 1 || full[0].Name != "own" {
		t.Errorf("skills = %+v, %v; want only own", full, err)
	}
	summaries, err := store.EnabledSkillSummariesForAgent(ctx, agentID)
	if err != nil || len(summaries) != 1 || summaries[0].Name != "own" {
		t.Errorf("summaries = %+v, %v; want only own", summaries, err)
	}
}
