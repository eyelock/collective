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
	lookup := func(deactivated ...string) (string, string, error) {
		t.Helper()
		exec(`UPDATE partners SET deactivated_at = CASE WHEN id = ANY($3::uuid[]) THEN now() END
			WHERE id IN ($1, $2)`, first, second, deactivated)
		return store.LookupSender(ctx, "email", address)
	}

	for _, c := range []struct {
		name, deactivated, wantPartner, wantCollective string
	}{
		{"deactivated in the first", first, second, secondID},
		{"deactivated in the second", second, first, firstID},
	} {
		partner, collective, err := lookup(c.deactivated)
		if err != nil || partner != c.wantPartner || collective != c.wantCollective {
			t.Errorf("%s: LookupSender = (%q, %q, %v), want (%q, %q)",
				c.name, partner, collective, err, c.wantPartner, c.wantCollective)
		}
	}
	if partner, _, err := lookup(first, second); err == nil {
		t.Errorf("deactivated in both: LookupSender matched %q, want no match", partner)
	}
	if _, _, err := lookup(); err != nil {
		t.Errorf("reactivated: LookupSender: %v", err)
	}
}
