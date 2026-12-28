package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of who is listed and who is given a bundle. Opt-in: needs
// a migrated, seeded database in DEMO_SEED_DSN.
func TestPublishedAgentReadsByCaller(t *testing.T) {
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
	other := one(`SELECT id::text FROM partners WHERE collective_id = $1 AND username = 'noor'`, cid)
	ws := one(`SELECT id::text FROM workspaces WHERE collective_id = $1 AND slug = 'sam'`, cid)

	var owners, agents []string
	owner := func(name, visibility string) (id, username string) {
		username = "db-pub-" + name + "-" + stamp
		id = one(`INSERT INTO partners (collective_id, username, display_name, profile_visibility)
			VALUES ($1, $2, $2, $3) RETURNING id::text`, cid, username, visibility)
		owners = append(owners, id)
		return id, username
	}
	publish := func(ownerID, name string) string {
		id := one(`INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification, system_prompt)
			VALUES ($1, $2, $3, $4, 'assistant', 'the-prompt') RETURNING id::text`,
			cid, ws, ownerID, "db-pub-"+name+"-"+stamp)
		agents = append(agents, id)
		exec(`INSERT INTO agent_publications (collective_id, agent_id, owner_partner) VALUES ($1, $2, $3)`, cid, id, ownerID)
		return id
	}
	t.Cleanup(func() {
		exec(`DELETE FROM agents WHERE id = ANY($1::uuid[])`, agents)
		exec(`DELETE FROM partners WHERE id = ANY($1::uuid[])`, owners)
	})

	publicID, publicName := owner("public", "public")
	insideID, insideName := owner("inside", "collective")
	privateID, privateName := owner("private", "private")
	goneID, goneName := owner("gone", "public")
	open := publish(publicID, "open")
	hidden := publish(publicID, "hidden")
	withdrawn := publish(publicID, "withdrawn")
	inside := publish(insideID, "inside")
	private := publish(privateID, "private")
	gone := publish(goneID, "gone")
	exec(`UPDATE agents SET hidden_at = now() WHERE id = $1`, hidden)
	exec(`UPDATE agents SET withdrawn_at = now() WHERE id = $1`, withdrawn)
	exec(`UPDATE partners SET deactivated_at = now() WHERE id = $1`, goneID)

	collectives, err := newCollectiveCache(ctx, pool)
	if err != nil {
		t.Fatalf("collective cache: %v", err)
	}
	s := &server{
		db: pool, logger: discardLogger(), collectives: collectives,
		publications: pgxPublicationStore{pool: pool},
		visibility:   pgxVisibilityDB{pool: pool}, rbac: pgxRBACStore{pool: pool},
		workspaces: pgxWorkspaceStore{pool: pool},
	}

	get := func(h http.HandlerFunc, caller, id, username string) (int, string) {
		t.Helper()
		r := httptest.NewRequest(http.MethodGet, "/?collective_id=c0", nil)
		r.SetPathValue("id", id)
		r.SetPathValue("username", username)
		if caller != "" {
			c := context.WithValue(r.Context(), ctxKeyPartnerID, caller)
			r = r.WithContext(context.WithValue(c, ctxKeyCollectiveSlug, "c0"))
		}
		w := httptest.NewRecorder()
		h(w, r)
		return w.Code, w.Body.String()
	}
	listed := func(raw string) []string {
		t.Helper()
		var body struct {
			Plugins []struct {
				Source string `json:"source"`
			} `json:"plugins"`
		}
		if err := json.Unmarshal([]byte(raw), &body); err != nil {
			t.Fatalf("decode %s: %v", raw, err)
		}
		var ids []string
		for _, p := range body.Plugins {
			id := strings.TrimSuffix(p.Source[strings.Index(p.Source, "/v1/agents/")+len("/v1/agents/"):], "/bundle")
			if slices.Contains(agents, id) {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return ids
	}
	sorted := func(ids ...string) []string { slices.Sort(ids); return ids }

	for _, tc := range []struct {
		label, caller string
		want          []string
	}{
		{"signed out", "", sorted(open)},
		{"signed in", other, sorted(open, inside, private)},
		{"owner of a hidden agent", publicID, sorted(open, inside, private)},
	} {
		status, raw := get(s.handleMarketplaceJSON, tc.caller, "", "")
		if got := listed(raw); status != 200 || !slices.Equal(got, tc.want) {
			t.Errorf("%s listing: status %d, agents %v, want %v", tc.label, status, got, tc.want)
		}
	}

	for _, tc := range []struct {
		label, caller, username string
		want                    []string
	}{
		{"signed out, public", "", publicName, sorted(open)},
		{"signed out, collective", "", insideName, nil},
		{"signed out, private", "", privateName, nil},
		{"signed out, deactivated", "", goneName, nil},
		{"signed in, collective", other, insideName, sorted(inside)},
		{"signed in, private", other, privateName, sorted(private)},
		{"signed in, deactivated", other, goneName, nil},
	} {
		status, raw := get(s.handlePartnerMarketplaceJSON, tc.caller, "", tc.username)
		if got := listed(raw); status != 200 || !slices.Equal(got, tc.want) {
			t.Errorf("%s partner listing: status %d, agents %v, want %v", tc.label, status, got, tc.want)
		}
	}

	// A listing for an owner who is not shown reads like one for nobody.
	nobody := "db-pub-nobody-" + stamp
	_, unknown := get(s.handlePartnerMarketplaceJSON, "", "", nobody)
	_, notShown := get(s.handlePartnerMarketplaceJSON, "", "", insideName)
	if got := strings.ReplaceAll(notShown, insideName, nobody); got != unknown {
		t.Errorf("not shown = %s, unknown = %s", got, unknown)
	}

	_, notPublished := get(s.handleAgentBundle, "", "00000000-0000-0000-0000-000000000000", "")
	const (
		none = iota
		details
		full
	)
	for _, tc := range []struct {
		label, caller, agent string
		want                 int
	}{
		{"signed out, public", "", open, details},
		{"signed out, collective", "", inside, none},
		{"signed out, private", "", private, none},
		{"signed out, hidden", "", hidden, none},
		{"signed out, withdrawn", "", withdrawn, none},
		{"signed out, deactivated owner", "", gone, none},
		{"member, collective", other, inside, details},
		{"member, hidden", other, hidden, none},
		{"member, withdrawn", other, withdrawn, none},
		{"member, deactivated owner", other, gone, none},
		{"owner", insideID, inside, full},
		{"owner, hidden", publicID, hidden, full},
		{"owner, withdrawn", publicID, withdrawn, none},
	} {
		status, raw := get(s.handleAgentBundle, tc.caller, tc.agent, "")
		if tc.want == none {
			if status != 404 || raw != notPublished {
				t.Errorf("%s bundle: %d %s, want the unpublished 404 %s", tc.label, status, raw, notPublished)
			}
			continue
		}
		if status != 200 || strings.Contains(raw, "acl_contract") ||
			strings.Contains(raw, `"system_prompt"`) != (tc.want == full) {
			t.Errorf("%s bundle: status %d, want prompt %v: %s", tc.label, status, tc.want == full, raw)
		}
	}
}
