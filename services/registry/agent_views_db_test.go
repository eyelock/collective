package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of who is given what by the three agent reads and by the
// gateway's internal read. Opt-in: needs a migrated, seeded database in
// DEMO_SEED_DSN.
func TestAgentReadsByCaller(t *testing.T) {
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

	cid := one(`SELECT id::text FROM collectives WHERE slug = 'c0'`)
	partner := func(username string) string {
		return one(`SELECT id::text FROM partners WHERE collective_id = $1 AND username = $2`, cid, username)
	}
	owner, other := partner("sam"), partner("noor")
	ws := one(`SELECT id::text FROM workspaces WHERE collective_id = $1 AND slug = 'sam'`, cid)

	associate := one(`INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, $2, $2) RETURNING id::text`, cid, "db-views-"+stamp)
	agent := func(name string) string {
		return one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
			  system_prompt, response_field, runtime_url)
			VALUES ($1, $2, $3, $4, 'assistant', 'the-prompt', 'r', 'https://runtime.example') RETURNING id::text`,
			cid, ws, owner, "db-views-"+name+"-"+stamp)
	}
	shared, unshared, granted := agent("shared"), agent("unshared"), agent("granted")
	project := one(`INSERT INTO projects (collective_id, slug, display_name, created_by_partner)
		VALUES ($1, $2, $2, $3) RETURNING id::text`, cid, "db-views-"+stamp, owner)
	t.Cleanup(func() {
		exec(`DELETE FROM projects WHERE id = $1`, project)
		exec(`DELETE FROM agents WHERE id = ANY($1::uuid[])`, []string{shared, unshared, granted})
		exec(`DELETE FROM partners WHERE id = $1`, associate)
	})
	exec(`INSERT INTO network_membership (collective_id, workspace_id, introducer_partner_id, member_partner_id, tier)
		VALUES ($1, $2, $3, $4, 'associate')`, cid, ws, owner, associate)
	exec(`INSERT INTO project_shares (collective_id, project_id, agent_id, subject)
		VALUES ($1, $2, $3, $4)`, cid, project, shared, "partner:"+associate)
	exec(`INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES ($1, $2, $3, 'bounded')`,
		cid, granted, "partner:"+associate)

	collectives, err := newCollectiveCache(ctx, pool)
	if err != nil {
		t.Fatalf("collective cache: %v", err)
	}
	calls := &fakeCallTokens{ok: true, collective: cid}
	s := &server{
		db: pool, logger: discardLogger(), collectives: collectives, callTokens: calls,
		visibility: pgxVisibilityDB{pool: pool}, rbac: pgxRBACStore{pool: pool},
		workspaces: pgxWorkspaceStore{pool: pool},
	}

	get := func(h http.HandlerFunc, caller, id, query string) (int, []byte) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/"+query, nil)
		r.SetPathValue("id", id)
		c := context.WithValue(r.Context(), ctxKeyPartnerID, caller)
		r = r.WithContext(context.WithValue(c, ctxKeyCollectiveSlug, "c0"))
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code, w.Body.Bytes()
	}
	object := func(raw []byte, path ...string) map[string]any {
		t.Helper()
		var m map[string]any
		if err := json.Unmarshal(raw, &m); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		for _, p := range path {
			m, _ = m[p].(map[string]any)
		}
		return m
	}
	check := func(label string, view map[string]any, withConfig bool) {
		t.Helper()
		for key, want := range map[string]string{"system_prompt": "the-prompt", "runtime_url": "https://runtime.example"} {
			got, ok := view[key]
			if ok != withConfig || (withConfig && got != want) {
				t.Errorf("%s: %s = %v (present %v), want present %v", label, key, got, ok, withConfig)
			}
		}
		if view["hosted"] != true {
			t.Errorf("%s: hosted = %v, want true", label, view["hosted"])
		}
	}

	for _, tc := range []struct {
		label, caller, agent string
		getStatus, accStatus int
		allowed, withConfig  bool
	}{
		{"owner", owner, shared, 200, 200, true, true},
		{"refused partner", other, unshared, 200, 200, false, false},
		{"associate with a share", associate, shared, 200, 200, false, false},
		{"associate without a share", associate, unshared, 404, 404, false, false},
		{"associate granted but not shared", associate, granted, 404, 200, true, false},
	} {
		status, raw := get(s.handleGetAgent, tc.caller, tc.agent, "")
		if status != tc.getStatus {
			t.Errorf("%s get: status %d, want %d: %s", tc.label, status, tc.getStatus, raw)
		} else if status == 200 {
			check(tc.label+" get", object(raw), tc.withConfig)
		}
		status, raw = get(s.handleAccessCheck, tc.caller, tc.agent, "")
		if status != tc.accStatus {
			t.Errorf("%s access: status %d, want %d: %s", tc.label, status, tc.accStatus, raw)
		} else if status == 200 {
			check(tc.label+" access", object(raw, "agent"), tc.withConfig)
			if got := object(raw, "access")["allowed"]; got != tc.allowed {
				t.Errorf("%s access: allowed = %v, want %v", tc.label, got, tc.allowed)
			}
		}
	}

	// An allowed caller who cannot edit the agent may ask it, not read it.
	exec(`INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES ($1, $2, 'open', 'full')`, cid, unshared)
	_, raw := get(s.handleAccessCheck, other, unshared, "")
	if got := object(raw, "access")["allowed"]; got != true {
		t.Errorf("open agent: allowed = %v, want true", got)
	}
	check("allowed non-manager access", object(raw, "agent"), false)
	_, raw = get(s.handleGetAgent, other, unshared, "")
	check("allowed non-manager get", object(raw), false)

	// No list row carries either field, for anyone, the owner included.
	for label, caller := range map[string]string{"owner": owner, "partner": other, "associate": associate} {
		status, raw := get(s.handleListAgents, caller, "", "?limit=200&q=db-views-shared-"+stamp)
		var rows []map[string]any
		if err := json.Unmarshal(raw, &rows); err != nil || status != 200 || len(rows) != 1 {
			t.Errorf("%s list: status %d, rows %s, err %v; want one row", label, status, raw, err)
			continue
		}
		check(label+" list", rows[0], false)
	}

	// The gateway's read: configuration only when the named caller is allowed.
	for _, tc := range []struct {
		label, caller, agent string
		allowed              bool
	}{
		{"allowed partner", other, unshared, true},
		{"refused partner", other, shared, false},
		{"associate granted", associate, granted, true},
		{"associate on an open agent", associate, unshared, false},
	} {
		calls.caller = tc.caller
		status, raw := get(s.handleInternalAgentAccess, "", tc.agent, "")
		if status != 200 {
			t.Errorf("internal %s: status %d: %s", tc.label, status, raw)
			continue
		}
		if got := object(raw, "access")["allowed"]; got != tc.allowed {
			t.Errorf("internal %s: allowed = %v, want %v", tc.label, got, tc.allowed)
		}
		check("internal "+tc.label, object(raw, "agent"), tc.allowed)
	}
}
