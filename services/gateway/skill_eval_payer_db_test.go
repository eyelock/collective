package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the setting and of the payer stored on a run
// (ADR-0156 §4). Opt-in: needs a migrated database in DEMO_SEED_DSN.
func TestPgxEvalPayer_SettingAndRuns(t *testing.T) {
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
	cid := one(`INSERT INTO collectives (slug, name) VALUES ($1, $1) RETURNING id::text`, "db-payer-"+stamp)
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM skill_evals WHERE collective_id = $1`,
			`DELETE FROM skills WHERE collective_id = $1`,
			`DELETE FROM collective_eval_settings WHERE collective_id = $1`,
			`DELETE FROM workspaces WHERE collective_id = $1`,
			`DELETE FROM partners WHERE collective_id = $1`,
			`DELETE FROM collectives WHERE id = $1`,
		} {
			if _, err := pool.Exec(ctx, q, cid); err != nil {
				t.Errorf("tidy up: %s: %v", q, err)
			}
		}
	})
	admin := one(`INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, $2, $2) RETURNING id::text`, cid, "db-payer-"+stamp)
	ws := one(`INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $2) RETURNING id::text`, cid, "db-payer-"+stamp)
	skillID := one(`WITH s AS (
		INSERT INTO skills (collective_id, workspace_id, name, body_encrypted, body_iv, import_status, live_version_id)
		VALUES ($1, $2, 'payer', 'x', 'x', 'native', gen_random_uuid()) RETURNING id, live_version_id)
		INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, body_encrypted, body_iv, content_hash)
		SELECT live_version_id, id, $1, 1, 'payer', 'x', 'x', 'x' FROM s RETURNING skill_id::text`, cid, ws)

	store := pgxSilverStore{pool: pool}
	setting := func(want string) {
		t.Helper()
		got, err := store.EvalPayer(ctx, cid)
		if err != nil || got != want {
			t.Fatalf("setting = %q, %v; want %q", got, err, want)
		}
	}
	set := func(payer string) {
		t.Helper()
		if err := store.SetEvalPayer(ctx, cid, payer, admin); err != nil {
			t.Fatalf("set %q: %v", payer, err)
		}
		setting(payer)
	}

	// No row: the member, and saving the setting leaves the rest at the
	// platform defaults.
	setting(payerMember)
	set(payerCollective)
	threshold, minCases, _, err := store.CollectiveEvalSettings(ctx, cid)
	if err != nil || threshold != defaultSilverThreshold || minCases != 0 {
		t.Errorf("rubric = %v/%d, %v; want the platform defaults", threshold, minCases, err)
	}
	if _, err := pool.Exec(ctx, `UPDATE collective_eval_settings SET silver_pass_threshold = 0.9, min_case_count = 3 WHERE collective_id = $1`, cid); err != nil {
		t.Fatalf("set rubric: %v", err)
	}

	silverRun, err := store.InsertSilverRun(ctx, silverRunRow{SkillID: skillID, CollectiveID: cid, RunBy: admin, Payer: payerCollective})
	if err != nil {
		t.Fatalf("insert silver run: %v", err)
	}
	bronzeRun, err := pgxSkillEvalStore{pool: pool}.InsertSkillEval(ctx, skillEvalRow{
		SkillID: skillID, CollectiveID: cid, Status: "passed", RunBy: admin, Payer: payerCollective,
	})
	if err != nil {
		t.Fatalf("insert bronze run: %v", err)
	}
	goldRun, err := store.InsertSilverRun(ctx, silverRunRow{SkillID: skillID, CollectiveID: cid, RunBy: admin, Kind: "gold"})
	if err != nil {
		t.Fatalf("insert gold run: %v", err)
	}

	set(payerMember)
	threshold, minCases, _, err = store.CollectiveEvalSettings(ctx, cid)
	if err != nil || threshold != 0.9 || minCases != 3 {
		t.Errorf("rubric = %v/%d, %v; changing the payer must leave it", threshold, minCases, err)
	}

	// The change did not reach the past runs.
	want := map[string]string{silverRun: payerCollective, bronzeRun: payerCollective, goldRun: ""}
	list, err := store.ListRuns(ctx, skillID, cid)
	if err != nil || len(list) != len(want) {
		t.Fatalf("runs = %+v, %v", list, err)
	}
	for _, run := range list {
		if run.Payer != want[run.RunID] {
			t.Errorf("listed %s run payer = %q, want %q", run.Kind, run.Payer, want[run.RunID])
		}
		detail, ok, err := store.GetRun(ctx, skillID, run.RunID, cid)
		if err != nil || !ok || detail.Payer != want[run.RunID] {
			t.Errorf("%s run detail payer = %q (%v, %v), want %q", run.Kind, detail.Payer, ok, err, want[run.RunID])
		}
	}
}
