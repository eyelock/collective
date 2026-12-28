package main

import (
	"context"
	"os"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the queries that keep skill and agent changes in their
// workspace. Opt-in: needs a migrated, seeded database in DEMO_SEED_DSN.
func TestPgxPluginStoreStaysInWorkspace(t *testing.T) {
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
	store := pgxPluginStore{pool: pool}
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

	cid := one(`SELECT id::text FROM collectives WHERE slug = 'c0'`)
	partner := one(`SELECT id::text FROM partners WHERE collective_id = $1 LIMIT 1`, cid)
	otherCid := one(`INSERT INTO collectives (slug, name) VALUES ($1, 'db test') RETURNING id::text`, "db-own-"+stamp)
	workspace := func(collectiveID, name string) string {
		return one(`INSERT INTO workspaces (collective_id, slug, display_name)
			VALUES ($1, $2, $2) RETURNING id::text`, collectiveID, "db-own-"+name+"-"+stamp)
	}
	mine, theirs, far := workspace(cid, "mine"), workspace(cid, "theirs"), workspace(otherCid, "far")
	skill := func(collectiveID, wsID, name, status string) string {
		// A skill and its live version, in one statement (ADR-0186).
		return one(`WITH s AS (
			INSERT INTO skills (collective_id, workspace_id, name, body_encrypted, body_iv, import_status, live_version_id)
			VALUES ($1, $2, $3, 'x', 'x', $4, gen_random_uuid()) RETURNING id, live_version_id)
			INSERT INTO skill_versions (id, skill_id, collective_id, seq, name, body_encrypted, body_iv, content_hash)
			SELECT live_version_id, id, $1, 1, $3, 'x', 'x', 'x' FROM s RETURNING skill_id::text`,
			collectiveID, wsID, "db-own-"+name+"-"+stamp, status)
	}
	agent := func(wsID, name string) string {
		return one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
			  system_prompt, response_field, runtime_url)
			VALUES ($1, $2, $3, $4, 'assistant', 'p', 'r', 'http://x') RETURNING id::text`,
			cid, wsID, partner, "db-own-"+name+"-"+stamp)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM agents WHERE workspace_id = ANY($1::uuid[])`,
			`DELETE FROM plugins WHERE workspace_id = ANY($1::uuid[])`,
			`DELETE FROM skills WHERE workspace_id = ANY($1::uuid[])`,
			`DELETE FROM workspaces WHERE id = ANY($1::uuid[])`,
		} {
			exec(q, []string{mine, theirs, far})
		}
		exec(`DELETE FROM collectives WHERE id = $1`, otherCid)
	})

	lead, member, outsider := agent(mine, "lead"), agent(mine, "member"), agent(theirs, "outsider")
	own := skill(cid, mine, "own", "native")
	foreign := skill(cid, theirs, "foreign", "native")
	held := skill(cid, mine, "held", "scanning")
	distant := skill(otherCid, far, "distant", "native")

	for name, tc := range map[string]struct {
		skill string
		want  bool
	}{
		"own": {own, true}, "other workspace": {foreign, false},
		"not yet usable": {held, false}, "other collective": {distant, false},
	} {
		got, err := store.AttachSkillToAgent(ctx, lead, tc.skill)
		if err != nil || got != tc.want {
			t.Errorf("attach %s = %v, %v; want %v", name, got, err, tc.want)
		}
	}

	// A link to another workspace's skill, written directly, is not assembled.
	link := `INSERT INTO agent_skills (collective_id, agent_id, skill_id, enabled) VALUES ($1, $2, $3, true)`
	exec(link, cid, lead, foreign)
	assembled, err := store.ListEnabledSkillsForAgent(ctx, lead)
	if err != nil || len(assembled) != 1 || assembled[0].ID != own {
		t.Errorf("assembled skills = %+v, %v; want only the own skill", assembled, err)
	}

	// The database refuses a link that crosses collectives.
	if _, err := pool.Exec(ctx, link, cid, lead, distant); err == nil {
		t.Error("agent_skills accepted a skill of another collective")
	}

	pluginID, err := store.EnsureAgentPlugin(ctx, cid, mine, lead)
	if err != nil {
		t.Fatalf("ensure plugin: %v", err)
	}
	pluginLink := `INSERT INTO plugin_skills (collective_id, plugin_id, skill_id) VALUES ($1, $2, $3)`
	if _, err := pool.Exec(ctx, pluginLink, cid, pluginID, distant); err == nil {
		t.Error("plugin_skills accepted a skill of another collective")
	}
	exec(pluginLink, cid, pluginID, foreign)
	if got, err := store.ListSkillsForPluginWithBody(ctx, pluginID); err != nil || len(got) != 0 {
		t.Errorf("plugin skills = %+v, %v; want none from another workspace", got, err)
	}

	if moved, err := store.SetAgentPlugin(ctx, outsider, pluginID); err != nil || moved {
		t.Errorf("another workspace's agent joined the plugin: %v, %v", moved, err)
	}
	if err := store.SetPrimaryAgent(ctx, pluginID, outsider); err != nil {
		t.Fatalf("set primary: %v", err)
	}
	primary := `SELECT primary_agent_id::text FROM plugins WHERE id = $1`
	if got := one(primary, pluginID); got != lead {
		t.Errorf("primary agent = %s, want the lead %s", got, lead)
	}

	// An agent recorded in a plugin of another workspace is neither listed
	// nor assembled there, and gets its own plugin back.
	exec(`UPDATE agents SET plugin_id = $2 WHERE id = $1`, outsider, pluginID)
	if moved, err := store.SetAgentPlugin(ctx, member, pluginID); err != nil || !moved {
		t.Fatalf("add member: %v, %v", moved, err)
	}
	ids := func(rows []agentRow, err error) []string {
		t.Helper()
		if err != nil {
			t.Fatalf("list agents: %v", err)
		}
		var out []string
		for _, r := range rows {
			out = append(out, r.ID)
		}
		return out
	}
	if got := ids(store.ListPluginAgents(ctx, pluginID)); slices.Contains(got, outsider) {
		t.Errorf("assembly holds another workspace's agent: %v", got)
	}
	listed, err := store.ListAgentSkillsForPlugin(ctx, pluginID)
	if err != nil || len(listed) != 1 || listed[0].SkillID != own {
		t.Errorf("plugin page skills = %+v, %v; want only the own skill", listed, err)
	}
	members, err := store.GetAgentBundleAgents(ctx, lead)
	if got := ids(members, err); !slices.Equal(got, []string{member}) {
		t.Errorf("members = %v, want %v", got, []string{member})
	}
	if len(members) > 0 && (members[0].SystemPrompt != "" || members[0].Frontmatter != nil) {
		t.Errorf("members carry more than they need: %+v", members[0])
	}
	if got, err := store.EnsureAgentPlugin(ctx, cid, theirs, outsider); err != nil || got == pluginID {
		t.Errorf("outsider's plugin = %s, %v; want one of its own", got, err)
	}

	// Removing the lead detaches it and hands the lead to the one that stays.
	if ok, err := store.DetachAgentFromBundle(ctx, member, lead); err != nil || !ok {
		t.Fatalf("detach: %v, %v", ok, err)
	}
	if got := one(primary, pluginID); got != member {
		t.Errorf("primary agent = %s, want %s", got, member)
	}
	if ok, err := store.DetachAgentFromBundle(ctx, member, lead); err != nil || ok {
		t.Errorf("second detach = %v, %v; want false", ok, err)
	}
	// Its old plugin's name is taken, so the new one gets another.
	if got, err := store.EnsureAgentPlugin(ctx, cid, mine, lead); err != nil || got == pluginID {
		t.Errorf("detached agent's plugin = %s, %v; want a new one", got, err)
	}
}
