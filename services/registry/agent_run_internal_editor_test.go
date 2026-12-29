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

// Live-Postgres test of the internal read's editor answer (?editor=1), which the
// gateway gates an agent's evals on. Opt-in: a migrated, seeded database in
// DEMO_SEED_DSN.
func TestInternalAgentAccessSaysWhoCanEdit(t *testing.T) {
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
	name := "db-editor-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := pool.QueryRow(ctx, q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	cid := one(`SELECT id::text FROM collectives WHERE slug = 'c0'`)
	owner := one(`INSERT INTO partners (collective_id, username, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, name+"-o")
	other := one(`INSERT INTO partners (collective_id, username, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, name+"-x")
	ws := one(`INSERT INTO workspaces (collective_id, slug, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, name)
	agent := one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification, system_prompt, response_field, runtime_url)
		VALUES ($1, $2, $3, $4, 'assistant', 'secret', 'answer', '') RETURNING id::text`, cid, ws, owner, name)
	t.Cleanup(func() {
		_, _ = pool.Exec(ctx, `DELETE FROM agents WHERE id = $1`, agent)
		_, _ = pool.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, ws)
		_, _ = pool.Exec(ctx, `DELETE FROM partners WHERE id = ANY($1::uuid[])`, []string{owner, other})
	})

	s := &server{logger: discardLogger(), db: pool, visibility: pgxVisibilityDB{pool: pool},
		rbac: pgxRBACStore{pool: pool}, workspaces: pgxWorkspaceStore{pool: pool}}
	read := func(caller, query string) accessView {
		t.Helper()
		s.callTokens = &fakeCallTokens{ok: true, caller: caller, collective: cid}
		r := httptest.NewRequest(http.MethodGet, "/v1/internal/agents/x/access"+query, nil)
		r.SetPathValue("id", agent)
		w := httptest.NewRecorder()
		s.handleInternalAgentAccess(w, r)
		var v accessView
		if w.Code != http.StatusOK {
			t.Fatalf("status = %d: %s", w.Code, w.Body)
		}
		if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
			t.Fatal(err)
		}
		return v
	}

	// The agent has no grants: nobody but its owner may ask it.
	if v := read(owner, "?editor=1"); !v.Manages || v.Agent.SystemPrompt == nil {
		t.Errorf("owner: %+v", v)
	}
	if v := read(owner, ""); v.Manages {
		t.Error("manages is answered only when asked")
	}
	if _, err := pool.Exec(ctx, `INSERT INTO agent_acls (collective_id, agent_id, subject, level) VALUES ($1, $2, $3, 'full')`,
		cid, agent, "partner:"+other); err != nil {
		t.Fatal(err)
	}
	if v := read(other, "?editor=1"); !v.Access.Allowed || v.Manages {
		t.Errorf("a member who can only ask: %+v", v)
	}
}
