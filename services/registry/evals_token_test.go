package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestCreateToken_ScopesAndEndDates(t *testing.T) {
	in := func(d time.Duration) string {
		return `,"expires_at":"` + time.Now().Add(d).UTC().Format(time.RFC3339) + `"`
	}
	const day = 24 * time.Hour
	for name, tc := range map[string]struct {
		body   string
		status int
		scope  string
	}{
		"no scope is workspace:read": {``, http.StatusCreated, "workspace:read"},
		"write, no end date":         {`,"scope":"workspace:write"`, http.StatusCreated, "workspace:write"},
		"evals, 89 days":             {`,"scope":"evals:run"` + in(89*day), http.StatusCreated, "evals:run"},
		"unknown scope":              {`,"scope":"admin"`, http.StatusBadRequest, ""},
		"a scope with a space":       {`,"scope":"evals:run "` + in(day), http.StatusBadRequest, ""},
		"two scopes":                 {`,"scope":"workspace:read evals:run"` + in(day), http.StatusBadRequest, ""},
		"evals, no end date":         {`,"scope":"evals:run"`, http.StatusBadRequest, ""},
		"evals, null end date":       {`,"scope":"evals:run","expires_at":null`, http.StatusBadRequest, ""},
		"evals, ended already":       {`,"scope":"evals:run"` + in(-time.Minute), http.StatusBadRequest, ""},
		"evals, 91 days":             {`,"scope":"evals:run"` + in(91*day), http.StatusBadRequest, ""},
		"evals, not a date":          {`,"scope":"evals:run","expires_at":"soon"`, http.StatusBadRequest, ""},
	} {
		t.Run(name, func(t *testing.T) {
			made := ""
			ts := &fakeTokenStore{createFn: func(_ context.Context, _, name, scope, _ string, _ *time.Time) (TokenRow, error) {
				made = scope
				return TokenRow{ID: "t", Name: name, Scope: scope}, nil
			}}
			r := tokenRequest("POST", "/v1/workspaces/my-ws/tokens", `{"name":"ci"`+tc.body+`}`)
			r.SetPathValue("slug", "my-ws")
			w := httptest.NewRecorder()
			tokenServer(ts).handleCreateToken(w, r)
			if w.Code != tc.status || made != tc.scope {
				t.Fatalf("status = %d, made %q: %s", w.Code, made, w.Body)
			}
		})
	}
}

func TestInternalEvalsTokenCheck(t *testing.T) {
	const token = "cpt_feed"
	sum := sha256.Sum256([]byte(token))
	hash := hex.EncodeToString(sum[:])
	owner := &evalsTokenOwner{TokenID: "t", PartnerID: "p", CollectiveSlug: "c0"}
	for name, tc := range map[string]struct {
		callOK bool
		body   string
		found  *evalsTokenOwner
		err    error
		status int
		looked bool
	}{
		"usable":              {true, `{"token":"cpt_feed"}`, owner, nil, http.StatusOK, true},
		"no usable token":     {true, `{"token":"cpt_feed"}`, nil, nil, http.StatusNotFound, true},
		"store failed":        {true, `{"token":"cpt_feed"}`, nil, errors.New("down"), http.StatusInternalServerError, true},
		"not an access token": {true, `{"token":"eyJ.x.y"}`, owner, nil, http.StatusNotFound, false},
		"no body":             {true, ``, owner, nil, http.StatusNotFound, false},
		"no call-token":       {false, `{"token":"cpt_feed"}`, owner, nil, http.StatusUnauthorized, false},
	} {
		t.Run(name, func(t *testing.T) {
			looked := false
			calls := &fakeCallTokens{ok: tc.callOK, collective: "c-uuid"}
			s := &server{logger: discardLogger(), callTokens: calls, tokens: &fakeTokenStore{
				evalsFn: func(_ context.Context, h string) (*evalsTokenOwner, error) {
					looked = h == hash
					return tc.found, tc.err
				},
			}}
			w := httptest.NewRecorder()
			s.handleInternalEvalsTokenCheck(w, httptest.NewRequest(http.MethodPost, "/v1/internal/evals-tokens/check", strings.NewReader(tc.body)))
			if w.Code != tc.status || looked != tc.looked {
				t.Fatalf("status = %d, looked up = %v: %s", w.Code, looked, w.Body)
			}
			if calls.gotAud != internalEvalsTokenAudience {
				t.Errorf("audience = %q", calls.gotAud)
			}
		})
	}
}

// Live-Postgres test of which lookup takes which token. Opt-in: needs a
// migrated database in DEMO_SEED_DSN.
func TestPgxTokenStore_Scopes(t *testing.T) {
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
	stamp := "db-evtok-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	var cid, partner string
	if err := pool.QueryRow(ctx, `INSERT INTO collectives (slug, name) VALUES ($1, $1) RETURNING id::text`, stamp).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM partners WHERE collective_id = $1`, `DELETE FROM collectives WHERE id = $1`} {
			if _, err := pool.Exec(ctx, q, cid); err != nil {
				t.Errorf("tidy up: %v", err)
			}
		}
	})
	if err := pool.QueryRow(ctx, `INSERT INTO partners (collective_id, username, display_name) VALUES ($1, $2, $2) RETURNING id::text`, cid, stamp).Scan(&partner); err != nil {
		t.Fatal(err)
	}

	store := pgxTokenStore{pool: pool}
	days := func(n int) *time.Time {
		at := time.Now().Add(time.Duration(n) * 24 * time.Hour)
		return &at
	}
	// make goes round the handler's checks, as a token from before them did.
	make := func(name, scope string, ends *time.Time) (id, hash string) {
		t.Helper()
		hash = stamp + name
		row, err := store.CreateToken(ctx, partner, name, scope, hash, ends)
		if err != nil {
			t.Fatal(err)
		}
		return row.ID, hash
	}
	takes := func(hash string, git, evals bool) {
		t.Helper()
		got, err := store.LookupToken(ctx, hash)
		if err != nil || (got == partner) != git {
			t.Errorf("%s: git = %q, %v; want %v", hash, got, err, git)
		}
		owner, err := store.LookupEvalsToken(ctx, hash)
		if err != nil || (owner != nil) != evals {
			t.Errorf("%s: evals = %+v, %v; want %v", hash, owner, err, evals)
		}
	}

	id, good := make("good", scopeEvalsRun, days(89))
	takes(good, false, true)
	owner, err := store.LookupEvalsToken(ctx, good)
	if err != nil || owner == nil || *owner != (evalsTokenOwner{TokenID: id, TokenName: "good", PartnerID: partner, Username: stamp, CollectiveID: cid, CollectiveSlug: stamp}) {
		t.Fatalf("owner = %+v, %v", owner, err)
	}
	for name, ends := range map[string]*time.Time{"no-end": nil, "ended": days(-1), "too-long": days(120)} {
		_, h := make(name, scopeEvalsRun, ends)
		takes(h, false, false)
	}
	for name, scope := range map[string]string{"read": scopeWorkspaceRead, "write": scopeWorkspaceWrite, "any-text": "whatever"} {
		_, h := make(name, scope, nil)
		takes(h, true, false)
	}

	if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at = now() WHERE id = $1`, partner); err != nil {
		t.Fatal(err)
	}
	takes(good, false, false)
	if _, err := pool.Exec(ctx, `UPDATE partners SET deactivated_at = NULL WHERE id = $1`, partner); err != nil {
		t.Fatal(err)
	}
	takes(good, false, true)
	if n, err := store.RevokeToken(ctx, id, partner); err != nil || n != 1 {
		t.Fatalf("revoke: %d, %v", n, err)
	}
	takes(good, false, false)
}
