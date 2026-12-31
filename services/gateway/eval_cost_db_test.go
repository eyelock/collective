package main

import (
	"context"
	"math"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the price lookup, the calls a run records and the cost
// read from the ledger. Opt-in: needs a migrated database in DEMO_SEED_DSN.
func TestPgxEvalCost(t *testing.T) {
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
	stamp := strconv.FormatInt(time.Now().UnixNano(), 36)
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
	cid := one(`INSERT INTO collectives (slug, name) VALUES ($1, $1) RETURNING id::text`, "db-cost-"+stamp)
	model := "db-cost-model-" + stamp
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM llm_usage WHERE collective_id = $1`,
			`DELETE FROM skill_evals WHERE collective_id = $1`,
			`DELETE FROM skills WHERE collective_id = $1`,
			`DELETE FROM workspaces WHERE collective_id = $1`,
			`DELETE FROM collectives WHERE id = $1`,
		} {
			if _, err := pool.Exec(ctx, q, cid); err != nil {
				t.Errorf("tidy up: %s: %v", q, err)
			}
		}
		if _, err := pool.Exec(ctx, `DELETE FROM llm_price_book WHERE model = $1`, model); err != nil {
			t.Errorf("tidy up price: %v", err)
		}
	})
	ws := one(`INSERT INTO workspaces (collective_id, slug, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, "db-cost-"+stamp)
	skillID := one(`WITH s AS (
		INSERT INTO skills (collective_id, workspace_id, name, body_encrypted, body_iv, import_status, live_version_id)
		VALUES ($1, $2, 'cost', 'x', 'x', 'native', gen_random_uuid()) RETURNING id, live_version_id)
		INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, body_encrypted, body_iv, content_hash)
		SELECT live_version_id, id, $1, 1, 'cost', 'x', 'x', 'x' FROM s RETURNING skill_id::text`, cid, ws)
	exec(`INSERT INTO llm_price_book (vendor, model, input_per_mtok, output_per_mtok, cache_read_per_mtok, cache_write_per_mtok)
		VALUES ('anthropic', $1, 1, 10, 2, 3)`, model)

	store := pgxEvalCostStore{pool: pool}
	// A dated snapshot prices off its base, as the ledger does.
	price, found, err := store.EvalPrice(ctx, "anthropic", model+"-20260101")
	if err != nil || !found || price != (evalPrice{Input: 1, Output: 10, CacheRead: 2, CacheWrite: 3}) {
		t.Fatalf("price = %+v, %v, %v", price, found, err)
	}
	if _, found, err := store.EvalPrice(ctx, "anthropic", "no-such-"+stamp); err != nil || found {
		t.Fatalf("unknown model priced: %v, %v", found, err)
	}

	// A Bronze run, inserted with the id its usage record already names.
	runID := one(`SELECT gen_random_uuid()::text`)
	got, err := pgxSkillEvalStore{pool: pool}.InsertSkillEval(ctx, skillEvalRow{
		ID: runID, SkillID: skillID, CollectiveID: cid, Status: "passed", Vendor: "anthropic", Model: model,
	})
	if err != nil || got != runID {
		t.Fatalf("insert = %q, %v, want %q", got, err, runID)
	}
	costOf := func() evalRunCost {
		t.Helper()
		costs, err := store.RunCosts(ctx, cid, []string{runID})
		if err != nil {
			t.Fatalf("costs: %v", err)
		}
		return costs[runID]
	}
	m := pricedModel{Vendor: "anthropic", Model: model}
	if c := costOf(); c.Status != costUnknown {
		t.Errorf("before the calls are recorded: %+v", c)
	}
	if err := store.AddRunCalls(ctx, runID, 2, 0); err != nil {
		t.Fatalf("record calls: %v", err)
	}
	usage := func(cost float64, priced bool) {
		exec(`INSERT INTO llm_usage (outbox_id, collective_id, source, vendor, model, input_tokens, cache_write_tokens,
			cache_read_tokens, output_tokens, computed_cost, currency, priced_at, occurred_at, key_source, eval_run_id)
			VALUES (gen_random_uuid(), $1, 'eval', 'anthropic', $2, 100, 0, 0, 50, $3, 'USD',
			CASE WHEN $4 THEN now() END, now(), 'platform', $5)`, cid, model, cost, priced, runID)
	}
	usage(0.25, true)
	if c := costOf(); c.Status != costPending {
		t.Errorf("with one of two records: %+v", c)
	}
	if _, found, err := store.LastRunTokens(ctx, cid, skillID, "bronze", m); err != nil || found {
		t.Errorf("a run the ledger is behind on is no basis: %v, %v", found, err)
	}
	usage(0.5, true)
	if c := costOf(); c.Status != costFinal || c.ActualUSD == nil || math.Abs(*c.ActualUSD-0.75) > 1e-9 {
		t.Errorf("with both records: %+v", c)
	}
	last, found, err := store.LastRunTokens(ctx, cid, skillID, "bronze", m)
	if err != nil || !found || last != (evalTokens{Input: 200, Output: 100}) {
		t.Errorf("last run = %+v, %v, %v", last, found, err)
	}
	// Two cases halve it.
	exec(`INSERT INTO skill_eval_cases (eval_id, case_id, prompt, results, with_passes, without_passes, total, skipped)
		VALUES ($1, 1, 'a', '{}', 0, 0, 1, false), ($1, 2, 'b', '{}', 0, 0, 1, false), ($1, 3, 'c', '{}', 0, 0, 0, true)`, runID)
	if last, _, _ := store.LastRunTokens(ctx, cid, skillID, "bronze", m); last != (evalTokens{Input: 100, Output: 50}) {
		t.Errorf("per case = %+v", last)
	}
	usage(0, false)
	if c := costOf(); c.Status != costNoPriceSet || c.ActualUSD != nil {
		t.Errorf("with an unpriced record: %+v", c)
	}
	// The vendor's dated name is the model asked for; a variant of it is not.
	for stored, want := range map[string]bool{
		model + "-20251001":   true,
		model + "-2025-10-01": true,
		model + "-mini":       false,
	} {
		exec(`UPDATE skill_evals SET model = $2 WHERE id = $1`, runID, stored)
		if _, found, err := store.LastRunTokens(ctx, cid, skillID, "bronze", m); err != nil || found != want {
			t.Errorf("run stored as %q: found = %v, %v, want %v", stored, found, err, want)
		}
	}
	if err := store.AddRunCalls(ctx, runID, 1, 1); err != nil {
		t.Fatalf("record calls: %v", err)
	}
	if _, found, _ := store.LastRunTokens(ctx, cid, skillID, "bronze", m); found {
		t.Errorf("a run with a failed call is no basis")
	}
}
