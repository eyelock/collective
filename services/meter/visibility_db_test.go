package main

import (
	"context"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of who sees which rows: an agent owner, a different
// member, an admin and a collective-owned agent, through the real queries in
// every grouping. Opt-in: needs a migrated database in DEMO_SEED_DSN.
func TestUsageAndAnalyticsVisibility(t *testing.T) {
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
	id := func(sql string, args ...any) string {
		t.Helper()
		var out string
		if err := pool.QueryRow(ctx, sql, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return out
	}
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}

	cid := id(`INSERT INTO collectives (slug, name) VALUES ($1, $1) RETURNING id::text`,
		"db-usage-"+strconv.FormatInt(time.Now().UnixNano(), 36))
	t.Cleanup(func() {
		for _, table := range []string{"usage_aggregates", "agents", "workspaces", "partners"} {
			exec(`DELETE FROM `+table+` WHERE collective_id = $1`, cid)
		}
		exec(`DELETE FROM collectives WHERE id = $1`, cid)
	})
	member := func(name string) string {
		return id(`INSERT INTO partners (collective_id, username, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, name)
	}
	owner, other, admin := member("owner"), member("other"), member("admin")
	home := id(`INSERT INTO workspaces (collective_id, slug, display_name) VALUES ($1, 'home', 'home') RETURNING id::text`, cid)
	shared := id(`INSERT INTO workspaces (collective_id, slug, display_name, owner_scope)
		VALUES ($1, 'shared', 'shared', 'collective') RETURNING id::text`, cid)
	agent := func(name string, ownerID any, workspace, scope string) string {
		return id(`INSERT INTO agents (collective_id, workspace_id, owner_partner, owner_scope, name, classification)
			VALUES ($1, $2, $3, $4, $5, 'assistant') RETURNING id::text`, cid, workspace, ownerID, scope, name)
	}
	mine := agent("mine", owner, home, "partner")
	theirs := agent("theirs", other, home, "partner")
	common := agent("common", nil, shared, "collective")

	// Each row has its own count, so a total says exactly which rows it holds.
	use := func(caller, agentID string, count int) {
		exec(`INSERT INTO usage_aggregates (collective_id, caller_partner, agent_id, owner_partner, engagement_level, period_day, status, interaction_count)
			VALUES ($1, $2, $3, $2, 'assistant', CURRENT_DATE, 'ok', $4)`, cid, caller, agentID, count)
	}
	use(other, mine, 1)   // another member calls the owner's agent
	use(owner, theirs, 2) // the owner calls another member's agent
	use(other, theirs, 4) // none of the owner's business
	use(other, common, 8) // a collective-owned agent
	use(owner, mine, 16)  // the owner's own call: not the other member's to see

	cases := []struct {
		name   string
		v      viewer
		usage  int64
		agents []string
	}{
		{"agent owner", viewer{partnerID: owner}, 1 + 2 + 8 + 16, []string{mine, common}},
		{"different member", viewer{partnerID: other}, 1 + 2 + 4 + 8, []string{theirs, common}},
		{"member with nothing of their own", viewer{partnerID: admin}, 8, []string{common}},
		{"admin", viewer{partnerID: admin, admin: true}, 1 + 2 + 4 + 8 + 16, []string{mine, theirs, common}},
	}
	store := pgxUsageStore{pool: pool}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rows, err := store.Usage(ctx, cid, c.v, nil)
			if err != nil {
				t.Fatalf("usage: %v", err)
			}
			var total int64
			for _, r := range rows {
				total += r.InteractionCount
			}
			if total != c.usage {
				t.Errorf("granular total = %d, want %d", total, c.usage)
			}
			for _, groupBy := range []string{"agent", "caller", "owner", "day", "week", "month", "status", "collective"} {
				grouped, _, err := store.GroupedUsage(ctx, cid, c.v, map[string][]string{"group_by": {groupBy}})
				if err != nil {
					t.Fatalf("group_by=%s: %v", groupBy, err)
				}
				var total int64
				for _, r := range grouped {
					total += r.InteractionCount
				}
				if total != c.usage {
					t.Errorf("group_by=%s total = %d, want %d", groupBy, total, c.usage)
				}
			}
			analytics, err := store.AgentAnalytics(ctx, cid, c.v, nil)
			if err != nil {
				t.Fatalf("analytics: %v", err)
			}
			got := map[string]bool{}
			for _, a := range analytics {
				got[a.AgentID] = true
			}
			if len(got) != len(c.agents) {
				t.Errorf("analytics agents = %v, want %v", got, c.agents)
			}
			for _, want := range c.agents {
				if !got[want] {
					t.Errorf("analytics lacks agent %s", want)
				}
			}
		})
	}
}
