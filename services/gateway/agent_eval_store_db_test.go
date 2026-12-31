package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the stored suite, and of what deleting its agent takes
// with it. Opt-in: a migrated, seeded database in DEMO_SEED_DSN.
func TestPgxAgentEvalSuite(t *testing.T) {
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
	store := pgxAgentEvalStore{pool: pool}
	name := "db-suite-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	cid := one(`SELECT id::text FROM collectives WHERE slug = 'c0'`)
	owner := one(`SELECT id::text FROM partners WHERE collective_id = $1 LIMIT 1`, cid)
	ws := one(`INSERT INTO workspaces (collective_id, slug, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, name)
	agent := one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field, runtime_url)
		VALUES ($1, $2, $3, $4, 'assistant', 'p', 'answer', '') RETURNING id::text`, cid, ws, owner, name)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agents WHERE id = $1`, agent)
		_, _ = pool.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, ws)
	})

	if _, found, err := store.GetAgentEvalSuite(ctx, agent, cid); err != nil || found {
		t.Fatalf("new agent: found %v, %v", found, err)
	}
	save := func(doc string, from, wantRevision int, wantSaved bool) {
		t.Helper()
		revision, saved, err := store.SaveAgentEvalSuite(ctx, agent, cid, []byte(doc), from)
		if err != nil || saved != wantSaved || revision != wantRevision {
			t.Fatalf("save from %d = %d, %v, %v; want %d, %v", from, revision, saved, err, wantRevision, wantSaved)
		}
	}
	save(`{"evals":[{"id":1}]}`, 1, 0, false) // nothing stored at revision 1
	save(`{"evals":[{"id":1}]}`, 0, 1, true)
	save(`{"evals":[{"id":9}]}`, 0, 0, false)
	save(`{"evals":[{"id":2}]}`, 1, 2, true)
	save(`{"evals":[{"id":9}]}`, 1, 0, false)
	suite, found, err := store.GetAgentEvalSuite(ctx, agent, cid)
	if err != nil || !found || suite.Revision != 2 || string(suite.Evals) != `{"evals": [{"id": 2}]}` {
		t.Fatalf("stored = %d %s, %v, %v", suite.Revision, suite.Evals, found, err)
	}

	run, err := store.InsertAgentEvalRun(ctx, agentEvalRunRow{AgentID: agent, CollectiveID: cid, RunBy: owner,
		Tested: agentEvalTested{Prompt: "p", Model: &pricedModel{Vendor: "v", Model: "m"}, Cases: []evalCase{{ID: 1, Prompt: "c"}}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetAgentEvalTested(ctx, run, agentEvalTested{Prompt: "p2"}, true); err != nil {
		t.Fatal(err)
	}
	got, found, err := store.GetAgentEvalRun(ctx, run, agent, cid)
	if err != nil || !found || got.tested == nil || got.tested.Prompt != "p2" || !got.partnerRuntime || got.runBy != owner {
		t.Fatalf("copy read back = %+v, %v, %v", got.tested, found, err)
	}
	listed, err := store.ListAgentEvalRuns(ctx, agent, cid)
	if err != nil || len(listed) != 1 || listed[0].tested == nil || listed[0].tested.Prompt != "p2" {
		t.Fatalf("copy listed = %+v, %v", listed, err)
	}
	if err := store.InsertAgentEvalCase(ctx, run, agentEvalCaseRow{CaseID: 1, Prompt: "p"}); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, `DELETE FROM agents WHERE id = $1`, agent); err != nil {
		t.Fatalf("delete agent: %v", err)
	}
	for table, q := range map[string]string{
		"suites": `SELECT count(*)::text FROM agent_eval_suites WHERE agent_id = $1`,
		"runs":   `SELECT count(*)::text FROM agent_evals WHERE agent_id = $1`,
	} {
		if n := one(q, agent); n != "0" {
			t.Errorf("%s left after deleting the agent: %s", table, n)
		}
	}
	if n := one(`SELECT count(*)::text FROM agent_eval_cases WHERE eval_id = $1`, run); n != "0" {
		t.Errorf("cases left after deleting the agent: %s", n)
	}
}
