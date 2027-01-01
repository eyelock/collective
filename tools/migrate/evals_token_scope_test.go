package main

import (
	"os"
	"slices"
	"testing"
)

// Live-Postgres test of the tokens that were there before the evals:run scope
// meant anything (ADR-0198), on a scratch database like the platform
// model-admin tests.

// beforeEvalsTokens is the last schema version that accepted any scope text.
const beforeEvalsTokens int64 = 20261231180000

// An older token whose text is already evals:run keeps the git address and does
// not open the eval routes. The two conditions are those of the registry's
// LookupToken and LookupEvalsToken.
func TestEvalsTokenScope_OlderTokensGainAndLoseNothing(t *testing.T) {
	// Read here too: tools/live-db-tests.sh finds the tests to run by this call.
	if os.Getenv("DEMO_SEED_DSN") == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	db := scratchDB(t)
	upTo(t, db, beforeEvalsTokens)
	mustExec(t, db, `INSERT INTO partners (collective_id, username, display_name)
		SELECT id, 'older-tokens', 'Older' FROM collectives WHERE slug = 'c0'`)
	mustExec(t, db, `INSERT INTO partner_tokens (partner_id, name, scope, token_hash, expires_at)
		SELECT p.id, t.name, t.scope, t.name, now() + make_interval(days => t.days)
		FROM partners p, (VALUES
			('no-end', 'evals:run', NULL::int),
			('month', 'evals:run', 30),
			('long', 'evals:run', 400),
			('write', 'workspace:write', NULL),
			('other', 'anything', 30)
		) AS t(name, scope, days)
		WHERE p.username = 'older-tokens'`)
	up(t, db)

	check := func(what, q string, want ...string) {
		t.Helper()
		if got := rowsOf(t, db, q); !slices.Equal(got, want) {
			t.Errorf("%s = %q, want %q", what, got, want)
		}
	}
	check("the git address takes", `SELECT name FROM partner_tokens
		WHERE scope <> 'evals:run' AND (expires_at IS NULL OR expires_at > now())
		ORDER BY name`, "long", "month", "no-end", "other", "write")
	check("the eval routes take", `SELECT name FROM partner_tokens
		WHERE scope = 'evals:run' AND expires_at > now() AND expires_at <= created_at + interval '91 days'`)
	check("the scopes", `SELECT name || ' ' || scope FROM partner_tokens ORDER BY name`,
		"long workspace:read", "month workspace:read", "no-end workspace:read", "other anything", "write workspace:write")
}
