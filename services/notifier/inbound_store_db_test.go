package main

import (
	"context"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test of the sender lookup. Opt-in: needs a migrated database in
// DEMO_SEED_DSN.
func TestPgxInboundStoreLookupSender_DeactivatedMember(t *testing.T) {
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

	const address = "two-collectives@inbound-lookup.test"
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}

	var secondID string
	if err := pool.QueryRow(ctx, `
		INSERT INTO collectives (slug, name) VALUES ('inbound-lookup', 'Inbound lookup')
		RETURNING id::text`).Scan(&secondID); err != nil {
		t.Fatalf("insert collective: %v", err)
	}
	t.Cleanup(func() { exec(`DELETE FROM collectives WHERE id=$1`, secondID) })

	// member adds one person to a collective with the shared address linked.
	member := func(collectiveID string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO partners (collective_id, username, display_name)
			VALUES ($1, 'inbound-lookup', 'Inbound lookup') RETURNING id::text`, collectiveID).Scan(&id); err != nil {
			t.Fatalf("insert partner: %v", err)
		}
		t.Cleanup(func() { exec(`DELETE FROM partners WHERE id=$1`, id) })
		exec(`INSERT INTO identity_links (collective_id, recipient_id, adapter, address)
			VALUES ($1, $2, 'email', $3)`, collectiveID, id, address)
		t.Cleanup(func() { exec(`DELETE FROM identity_links WHERE recipient_id=$1`, id) })
		return id
	}
	var firstID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM collectives WHERE slug='c0'`).Scan(&firstID); err != nil {
		t.Fatalf("collective c0: %v", err)
	}
	first, second := member(firstID), member(secondID)

	store := pgxInboundStore{pool: pool}
	// deactivate sets exactly the listed members as deactivated, then looks up.
	lookup := func(in string, deactivated ...string) (string, string, error) {
		t.Helper()
		exec(`UPDATE partners SET deactivated_at = CASE WHEN id = ANY($3::uuid[]) THEN now() END
			WHERE id IN ($1, $2)`, first, second, deactivated)
		return store.LookupSender(ctx, "email", address, in)
	}

	// Each collective's mailbox finds its own member for the shared address.
	for _, c := range []struct{ collective, want string }{{firstID, first}, {secondID, second}} {
		partner, collective, err := lookup(c.collective)
		if err != nil || partner != c.want || collective != c.collective {
			t.Errorf("LookupSender in %q = (%q, %q, %v), want (%q, %q)",
				c.collective, partner, collective, err, c.want, c.collective)
		}
	}
	// A member deactivated here is not matched, whatever they are elsewhere.
	if partner, _, err := lookup(firstID, first); err == nil {
		t.Errorf("deactivated: LookupSender matched %q, want no match", partner)
	}
	if partner, _, err := lookup(secondID, first); err != nil || partner != second {
		t.Errorf("active in the other: LookupSender = (%q, %v), want %q", partner, err, second)
	}
}

// Live-Postgres test of the subject lookup. Opt-in: needs a migrated database in
// DEMO_SEED_DSN.
func TestPgxInboundStoreLookupSubjectKind_Discussion(t *testing.T) {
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

	var collectiveID, discussionID string
	if err := pool.QueryRow(ctx, `
		WITH c AS (SELECT id FROM collectives WHERE slug='c0'),
		p AS (SELECT id FROM partners WHERE collective_id = (SELECT id FROM c) LIMIT 1),
		f AS (SELECT id FROM forums WHERE collective_id = (SELECT id FROM c) LIMIT 1)
		INSERT INTO discussions (collective_id, forum_id, topic, started_by)
		SELECT c.id, f.id, 'inbound lookup', p.id FROM c, f, p
		RETURNING collective_id::text, id::text`).Scan(&collectiveID, &discussionID); err != nil {
		t.Fatalf("insert discussion: %v", err)
	}
	t.Cleanup(func() { _, _ = pool.Exec(ctx, `DELETE FROM discussions WHERE id=$1`, discussionID) })

	store := pgxInboundStore{pool: pool}
	if kind, err := store.LookupSubjectKind(ctx, discussionID, collectiveID); err != nil || kind != "discussion" {
		t.Errorf("own collective: kind = %q, %v, want discussion", kind, err)
	}
	const other = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	if kind, err := store.LookupSubjectKind(ctx, discussionID, other); err != nil || kind != "unknown" {
		t.Errorf("another collective: kind = %q, %v, want unknown", kind, err)
	}
}
