package main

import (
	"context"
	"database/sql"
	"slices"
	"testing"

	"github.com/pressly/goose/v3"
)

// Live-Postgres tests of external_identities, on a scratch database like the
// platform model-admin tests.

// beforeExternalIdentities is a schema version that has identity_links only.
const beforeExternalIdentities int64 = 20261223190000

type handleData struct {
	db                *sql.DB
	collective        string
	ann, gone, nobody string // gone is deactivated; nobody has no link
	slackA, slackB    string
	orphan            string
}

// seedLinks writes links the way the previous release left them.
func seedLinks(t *testing.T) handleData {
	t.Helper()
	db := scratchDB(t)
	upTo(t, db, beforeExternalIdentities)
	d := handleData{db: db}
	one := func(q string, args ...any) string {
		t.Helper()
		var v string
		if err := db.QueryRow(q, args...).Scan(&v); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return v
	}
	d.collective = one(`SELECT id FROM collectives WHERE slug = 'c0'`)
	partner := func(name string, deactivated bool) string {
		return one(`INSERT INTO partners (collective_id, username, display_name, deactivated_at)
			VALUES ($1, $2, $2, CASE WHEN $3 THEN now() END) RETURNING id`, d.collective, name, deactivated)
	}
	d.ann, d.gone, d.nobody = partner("handles-ann", false), partner("handles-gone", true), partner("handles-nobody", false)
	integration := func(name string) string {
		return one(`INSERT INTO integrations (collective_id, owner_scope, kind, enabled_spines, display_name, credentials_encrypted, credentials_iv)
			VALUES ($1, 'collective', 'slack', '{}', $2, '\x00', '\x00') RETURNING id`, d.collective, name)
	}
	d.slackA, d.slackB = integration("handles-a"), integration("handles-b")
	d.orphan = one(`SELECT gen_random_uuid()`)

	link := func(kind, recipient, adapter, address string, integration any, minutesAgo int) {
		mustExec(t, db, `INSERT INTO identity_links (collective_id, recipient_kind, recipient_id, adapter, address, integration_id, created_at)
			VALUES ($1, $2, $3, $4, $5, $6, now() - make_interval(mins => $7))`,
			d.collective, kind, recipient, adapter, address, integration, minutesAgo)
	}
	// One handle in two letter cases, on one integration: the older is kept.
	link("partner", d.ann, "slack", "UANN", d.slackA, 60)
	link("partner", d.ann, "slack", "uann", d.slackA, 30)
	// The same handle on another integration, and on none.
	link("partner", d.ann, "slack", "UANN", d.slackB, 20)
	link("partner", d.ann, "slack", "UANN", nil, 10)
	// Email loses its integration, so these two are one.
	link("partner", d.ann, "email", "Ann@example.com", nil, 50)
	link("partner", d.ann, "email", "ann@example.com", d.slackA, 40)
	link("partner", d.ann, "github", "ann-gh", nil, 5)
	link("partner", d.gone, "slack", "UGONE", d.slackA, 5)
	// Nothing to bring across: no member, not a member's, or an adapter nothing looks up.
	link("partner", d.orphan, "slack", "UORPHAN", d.slackA, 5)
	link("collective", d.collective, "slack", "UTEAM", d.slackA, 5)
	link("partner", d.nobody, "web", "nobody", nil, 5)

	// A delivery route, so a notice sent out by email would show.
	mustExec(t, db, `INSERT INTO delivery_routes (collective_id, recipient_kind, recipient_id, adapter, address)
		VALUES ($1, 'partner', $2, 'email', 'ann@example.com')`, d.collective, d.ann)
	return d
}

func rowsOf(t *testing.T, db *sql.DB, q string, args ...any) []string {
	t.Helper()
	rows, err := db.Query(q, args...)
	if err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatalf("scan: %v", err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}

// check asserts what the upgrade leaves behind.
func (d handleData) check(t *testing.T) {
	t.Helper()
	// "adapter address integration", per member.
	held := func(partner string) []string {
		return rowsOf(t, d.db, `
			SELECT adapter || ' ' || address || ' ' || CASE integration_id::text WHEN $2 THEN 'a' WHEN $3 THEN 'b' ELSE COALESCE(integration_id::text, '-') END AS link
			FROM external_identities
			WHERE partner_id = $1 AND proven_at IS NULL AND ended_at IS NULL
			ORDER BY adapter, address COLLATE "C", CASE integration_id::text WHEN $2 THEN 1 WHEN $3 THEN 2 ELSE 0 END`, partner, d.slackA, d.slackB)
	}
	want := []string{"email Ann@example.com -", "github ann-gh -", "slack UANN -", "slack UANN a", "slack UANN b"}
	if got := held(d.ann); !slices.Equal(got, want) {
		t.Errorf("ann's links = %q, want %q", got, want)
	}
	if got := held(d.gone); !slices.Equal(got, []string{"slack UGONE a"}) {
		t.Errorf("a deactivated member's links = %q", got)
	}
	if n := count(t, d.db, `SELECT count(*) FROM external_identities`); n != 6 {
		t.Errorf("external_identities holds %d rows, want 6", n)
	}
	notified := rowsOf(t, d.db, `SELECT recipient_id::text FROM notifications WHERE notification_type = 'external_identity_unproven'`)
	if !slices.Equal(notified, []string{d.ann}) {
		t.Errorf("notices went to %q, want the one active member with links, %s", notified, d.ann)
	}
	if n := count(t, d.db, `SELECT count(*) FROM channel_deliveries`); n != 0 {
		t.Errorf("%d deliveries were queued, want none", n)
	}
	// The old table is as it was.
	if n := count(t, d.db, `SELECT count(*) FROM identity_links WHERE collective_id = $1`, d.collective); n != 11 {
		t.Errorf("identity_links holds %d rows, want all 11 kept", n)
	}
}

func TestExternalIdentities_CopiesLinksUnprovenAndTellsMembers(t *testing.T) {
	d := seedLinks(t)
	up(t, d.db)
	d.check(t)
	up(t, d.db)
	d.check(t)

	if err := goose.DownToContext(context.Background(), d.db, migrationsDir, beforeExternalIdentities); err != nil {
		t.Fatalf("migrate down: %v", err)
	}
	up(t, d.db)
	d.check(t)
}

// The previous release's link statements still run on the new schema, so a
// rollback keeps working.
func TestExternalIdentities_PreviousReleaseStatementsStillRun(t *testing.T) {
	d := seedLinks(t)
	up(t, d.db)

	const create = `
		INSERT INTO identity_links (collective_id, recipient_kind, recipient_id, adapter, address, integration_id)
		VALUES ($1, 'partner', $2, $3, $4, $5)
		ON CONFLICT (collective_id, adapter, address, integration_id)
		DO UPDATE SET recipient_id = $2 WHERE identity_links.recipient_id = $2
		RETURNING id::text`
	var id, again string
	if err := d.db.QueryRow(create, d.collective, d.nobody, "slack", "UNEW", d.slackA).Scan(&id); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := d.db.QueryRow(create, d.collective, d.nobody, "slack", "UNEW", d.slackA).Scan(&again); err != nil || again != id {
		t.Errorf("create again = %q, %v, want %q", again, err, id)
	}
	listed := rowsOf(t, d.db, `
		SELECT il.id::text
		FROM identity_links il
		LEFT JOIN integrations i ON i.id = il.integration_id
		WHERE il.collective_id = $1 AND il.recipient_kind = 'partner' AND il.recipient_id = $2 AND il.adapter = 'slack'
		ORDER BY il.adapter, il.address`, d.collective, d.nobody)
	if !slices.Equal(listed, []string{id}) {
		t.Errorf("list = %q, want %q", listed, id)
	}
	res, err := d.db.Exec(`
		DELETE FROM identity_links
		WHERE id = $1 AND collective_id = $2 AND recipient_kind = 'partner' AND recipient_id = $3`, id, d.collective, d.nobody)
	if err != nil {
		t.Fatalf("delete: %v", err)
	}
	if n, _ := res.RowsAffected(); n != 1 {
		t.Errorf("delete removed %d rows, want 1", n)
	}
}

// One member at a time holds a handle: on an integration, or for email in a
// collective.
func TestExternalIdentities_OneHolderPerHandle(t *testing.T) {
	d := seedLinks(t)
	up(t, d.db)

	insert := func(partner, adapter, address string, integration any, proven bool) error {
		_, err := d.db.Exec(`INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id, proven_at)
			VALUES ($1, $2, $3, $4, $5, CASE WHEN $6 THEN now() END)`, d.collective, partner, adapter, address, integration, proven)
		return err
	}
	accept := func(name string, err error) {
		t.Helper()
		if err != nil {
			t.Errorf("%s: refused: %v", name, err)
		}
	}
	refuse := func(name string, err error) {
		t.Helper()
		if err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	accept("a first proof", insert(d.ann, "slack", "UHELD", d.slackA, true))
	refuse("a second holder, in another letter case", insert(d.nobody, "slack", "uheld", d.slackA, true))
	accept("an unproven claim to a held handle", insert(d.nobody, "slack", "UHELD", d.slackA, false))
	accept("the same handle on another integration", insert(d.gone, "slack", "UHELD", d.slackB, true))
	accept("a first email proof", insert(d.ann, "email", "held@example.com", d.slackA, true))
	refuse("a second email holder through another sender", insert(d.nobody, "email", "HELD@example.com", d.slackB, true))
	refuse("one member's handle twice, with no integration", insert(d.ann, "github", "ANN-GH", nil, false))
	refuse("a proof naming no integration", insert(d.nobody, "github", "no-integration", nil, true))
	_, err := d.db.Exec(`UPDATE external_identities SET ended_at = now(), end_reason = 'unlinked' WHERE address = 'ann-gh'`)
	refuse("ending a claim that was never proven", err)
	_, err = d.db.Exec(`UPDATE external_identities SET ended_at = now() WHERE partner_id = $1 AND address = 'UHELD'`, d.ann)
	refuse("ending a proof with no reason", err)
	mustExec(t, d.db, `UPDATE external_identities SET ended_at = now(), end_reason = 'unlinked' WHERE partner_id = $1 AND address = 'UHELD'`, d.ann)
	_, err = d.db.Exec(`UPDATE external_identities SET proven_at = now() WHERE partner_id = $1 AND address = 'UHELD'`, d.nobody)
	accept("a new holder once the first has let go", err)
}
