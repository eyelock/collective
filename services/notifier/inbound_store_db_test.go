package main

import (
	"context"
	"os"
	"strings"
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

	// member adds one person to a collective who has proven the shared address.
	member := func(collectiveID string) string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO partners (collective_id, username, display_name)
			VALUES ($1, 'inbound-lookup', 'Inbound lookup') RETURNING id::text`, collectiveID).Scan(&id); err != nil {
			t.Fatalf("insert partner: %v", err)
		}
		t.Cleanup(func() { exec(`DELETE FROM partners WHERE id=$1`, id) })
		linkEmail(t, pool, collectiveID, id, address, true)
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

// linkEmail leaves a member's email link behind, proven or not, as the link and
// proof endpoints do.
func linkEmail(t *testing.T, pool *pgxpool.Pool, collectiveID, partnerID, address string, proven bool) {
	t.Helper()
	ctx := context.Background()
	if _, err := pool.Exec(ctx, `INSERT INTO identity_links (collective_id, recipient_id, adapter, address)
		VALUES ($1, $2, 'email', $3)`, collectiveID, partnerID, address); err != nil {
		t.Fatalf("link: %v", err)
	}
	if _, err := pool.Exec(ctx, `INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id, proven_at)
		VALUES ($1, $2, 'email', $3, CASE WHEN $4 THEN gen_random_uuid() END, CASE WHEN $4 THEN now() END)`,
		collectiveID, partnerID, address, proven); err != nil {
		t.Fatalf("proof: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM identity_links WHERE recipient_id=$1`,
			`DELETE FROM external_identities WHERE partner_id=$1`,
		} {
			if _, err := pool.Exec(ctx, q, partnerID); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
	})
}

// Live-Postgres test: an address counts for a reply only once its member has
// proven it and until that proof ends, only in their own collective, and
// whatever its letter case.
func TestPgxInboundStoreLookupSender_OnlyProvenAddresses(t *testing.T) {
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

	var collectiveID, partnerID, tag string
	if err := pool.QueryRow(ctx, `SELECT id::text, replace(gen_random_uuid()::text, '-', '') FROM collectives WHERE slug='c0'`).
		Scan(&collectiveID, &tag); err != nil {
		t.Fatalf("collective c0: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, $2, 'Lookup') RETURNING id::text`, collectiveID, "lookup-"+tag).Scan(&partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		if _, err := pool.Exec(ctx, `DELETE FROM partners WHERE id=$1`, partnerID); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	proven, unproven := "Proven-"+tag+"@lookup.test", "unproven-"+tag+"@lookup.test"
	linkEmail(t, pool, collectiveID, partnerID, proven, true)
	linkEmail(t, pool, collectiveID, partnerID, unproven, false)

	store := pgxInboundStore{pool: pool}
	for _, from := range []string{proven, strings.ToLower(proven), strings.ToUpper(proven)} {
		if got, _, err := store.LookupSender(ctx, "email", from, collectiveID); err != nil || got != partnerID {
			t.Errorf("LookupSender(%q) = %q, %v, want the member", from, got, err)
		}
	}
	if got, _, err := store.LookupSender(ctx, "email", unproven, collectiveID); err == nil {
		t.Errorf("unproven: LookupSender matched %q, want no match", got)
	}
	const elsewhere = "ffffffff-ffff-ffff-ffff-ffffffffffff"
	if got, _, err := store.LookupSender(ctx, "email", proven, elsewhere); err == nil {
		t.Errorf("another collective: LookupSender matched %q, want no match", got)
	}
	if _, err := pool.Exec(ctx, `UPDATE external_identities SET ended_at = now(), end_reason = 'unlinked'
		WHERE partner_id = $1 AND address = $2`, partnerID, proven); err != nil {
		t.Fatalf("end proof: %v", err)
	}
	if got, _, err := store.LookupSender(ctx, "email", proven, collectiveID); err == nil {
		t.Errorf("ended: LookupSender matched %q, want no match", got)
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
