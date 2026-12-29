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

// Live-Postgres test of who pays for an eval run a member starts (ADR-0156 §4),
// through the real policy read and cost query. The gateway names the runner as
// the record's owner; the second record is one that names nobody, which is
// shared as collective overhead under the default allocation. Opt-in: needs a
// migrated database in DEMO_SEED_DSN.
func TestEvalSpendIsBilledToItsRunner(t *testing.T) {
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
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	var cid, runner, other string
	if err := pool.QueryRow(ctx, `INSERT INTO collectives (slug, name) VALUES ($1, $1) RETURNING id::text`,
		"db-eval-"+strconv.FormatInt(time.Now().UnixNano(), 36)).Scan(&cid); err != nil {
		t.Fatalf("insert collective: %v", err)
	}
	t.Cleanup(func() {
		exec(`DELETE FROM llm_usage WHERE collective_id = $1`, cid)
		exec(`DELETE FROM collectives WHERE id = $1`, cid)
	})
	if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text, gen_random_uuid()::text`).Scan(&runner, &other); err != nil {
		t.Fatalf("member ids: %v", err)
	}
	record := func(caller string, owner any, cost float64) {
		t.Helper()
		exec(`INSERT INTO llm_usage (outbox_id, collective_id, source, vendor, model, computed_cost,
				priced_at, key_source, caller_partner, owner_partner, occurred_at)
			VALUES (gen_random_uuid(), $1, 'eval', 'anthropic', 'm', $2, now(), 'platform', $3, $4, now())`,
			cid, cost, caller, owner)
	}

	store := pgxDistributionStore{pool: pool}
	split := func(method string) map[string]float64 {
		t.Helper()
		policy, err := store.GetPolicy(ctx, cid)
		if err != nil {
			t.Fatalf("policy: %v", err)
		}
		if policy.ConciergeAllocation != "even" {
			t.Fatalf("concierge_cost_allocation = %q, want the default, even", policy.ConciergeAllocation)
		}
		policy.Method = method
		rows, err := store.PartnerCost(ctx, cid, method, time.Time{})
		if err != nil {
			t.Fatalf("cost: %v", err)
		}
		out := map[string]float64{}
		for _, p := range computeDistribution(policy, rows, nil).Partners {
			out[p.PartnerID] = p.Cost
		}
		return out
	}
	check := func(wantRunner, wantOther float64) {
		t.Helper()
		for _, method := range []string{"usage_proportional", "agent_owner"} {
			got := split(method)
			if math.Abs(got[runner]-wantRunner) > 1e-9 || math.Abs(got[other]-wantOther) > 1e-9 {
				t.Errorf("%s: runner pays %v and the other member %v, want %v and %v",
					method, got[runner], got[other], wantRunner, wantOther)
			}
		}
	}

	// The other member is a participant through a run of their own.
	record(other, other, 1)
	record(runner, runner, 4)
	check(4, 1)

	// The control: a record that names nobody is still shared evenly.
	record(runner, nil, 2)
	check(5, 2)
}
