package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/auth"
)

// Live-Postgres test of the fan-out and the drain around a deactivation. Opt-in:
// needs a migrated database in DEMO_SEED_DSN with no notifier running on it.
func TestChannelDeliveries_DeactivatedMember(t *testing.T) {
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

	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, q, args...); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	id := func(q string, args ...any) (out string) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(&out); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
		return out
	}

	cid := id(`SELECT id::text FROM collectives WHERE slug='c0'`)
	// Cleanups run last-in first-out: rows are removed before what they point at.
	member := func(name string) string {
		t.Helper()
		pid := id(`INSERT INTO partners (collective_id, username, display_name)
			VALUES ($1, $2, $2) RETURNING id::text`, cid, name)
		t.Cleanup(func() {
			exec(`DELETE FROM member_status_changes WHERE target_partner=$1`, pid)
			exec(`DELETE FROM partners WHERE id=$1`, pid)
		})
		return pid
	}
	leaver, stayer := member("delivery-leaver"), member("delivery-stayer")

	carrier := func(kind string) string {
		t.Helper()
		iid := id(`INSERT INTO integrations (collective_id, owner_scope, kind, display_name, credentials_encrypted, credentials_iv)
			VALUES ($1, 'collective', $2, 'delivery-test', '\x00', '\x00') RETURNING id::text`, cid, kind)
		t.Cleanup(func() { exec(`DELETE FROM integrations WHERE id=$1`, iid) })
		return iid
	}
	// One route of each adapter for the member who leaves, one for another.
	email, slack := carrier("email"), carrier("slack")
	for _, r := range []struct{ member, adapter, carrier, address string }{
		{leaver, "email", email, "leaver@delivery.test"},
		{leaver, "slack", slack, "CLEAVER"},
		{stayer, "email", email, "stayer@delivery.test"},
	} {
		rid := id(`INSERT INTO delivery_routes (collective_id, recipient_id, adapter, integration_id, address)
			VALUES ($1, $2, $3, $4, $5) RETURNING id::text`, cid, r.member, r.adapter, r.carrier, r.address)
		t.Cleanup(func() { exec(`DELETE FROM delivery_routes WHERE id=$1`, rid) })
	}

	// notify records a notification and runs the fan-out, as the projections do.
	notify := func(member string) string {
		t.Helper()
		var nid, subject string
		if err := pool.QueryRow(ctx, `INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			VALUES ($1, 'partner', $2, 'delivery_test', gen_random_uuid(), 'preview')
			RETURNING id::text, subject_id::text`, cid, member).Scan(&nid, &subject); err != nil {
			t.Fatalf("insert notification: %v", err)
		}
		t.Cleanup(func() { exec(`DELETE FROM notifications WHERE id=$1`, nid) })
		tx, err := pool.Begin(ctx)
		if err != nil {
			t.Fatalf("begin: %v", err)
		}
		if err := fanOutChannelDeliveries(ctx, tx, cid, "partner", member, "delivery_test", subject); err != nil {
			t.Fatalf("fan out: %v", err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatalf("commit: %v", err)
		}
		return nid
	}
	// states is "status/last_error" for each delivery of one notification.
	states := func(nid string) []string {
		t.Helper()
		rows, err := pool.Query(ctx, `SELECT status || '/' || COALESCE(last_error, '') FROM channel_deliveries
			WHERE notification_id=$1 ORDER BY 1`, nid)
		if err != nil {
			t.Fatalf("states: %v", err)
		}
		defer rows.Close()
		var out []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatalf("scan: %v", err)
			}
			out = append(out, s)
		}
		return out
	}

	var mu sync.Mutex
	var sends int
	gateway := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		sends++
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	}))
	t.Cleanup(gateway.Close)
	signer, err := auth.GenerateSigner("http://gw.local")
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	// drain reports how many deliveries reached the gateway.
	drain := func() int {
		t.Helper()
		sends = 0
		if _, err := drainDeliveries(ctx, discardLogger(), pool, gateway.URL, signer); err != nil {
			t.Fatalf("drain: %v", err)
		}
		return sends
	}
	want := func(step string, got, expected []string) {
		t.Helper()
		if !slices.Equal(got, expected) {
			t.Errorf("%s: deliveries = %q, want %q", step, got, expected)
		}
	}
	deactivate := func() { exec(`UPDATE partners SET deactivated_at=now() WHERE id=$1`, leaver) }
	reactivate := func() { exec(`UPDATE partners SET deactivated_at=NULL WHERE id=$1`, leaver) }
	// audit is the record the registry writes after a deactivation.
	audit := func() {
		exec(`INSERT INTO member_status_changes (collective_id, target_partner, actor_partner, action)
			VALUES ($1, $2, $3, 'deactivated')`, cid, leaver, stayer)
	}
	const closed = "permanent_failure/not sent: recipient was deactivated"
	sent := []string{"ok/", "ok/"}
	unsent := []string{closed, closed}

	// Queued, then deactivated before the send; the other member is unaffected.
	queued, other := notify(leaver), notify(stayer)
	deactivate()
	if n := drain(); n != 1 {
		t.Errorf("sends with one member deactivated = %d, want 1", n)
	}
	want("queued before deactivation", states(queued), unsent)
	want("other member", states(other), []string{"ok/"})

	// Nothing is queued while deactivated.
	during := notify(leaver)
	want("notified while deactivated", states(during), nil)

	// Another service can queue a row itself; the drain closes it.
	exec(`INSERT INTO channel_deliveries (notification_id, route_id, status)
		SELECT $1, id, 'pending' FROM delivery_routes WHERE recipient_id=$2`, during, leaver)
	if n := drain(); n != 0 {
		t.Errorf("sends for a row queued while deactivated = %d, want 0", n)
	}
	want("queued directly while deactivated", states(during), unsent)

	reactivate()
	if n := drain(); n != 0 {
		t.Errorf("sends after reactivation = %d, want 0", n)
	}
	after := notify(leaver)
	if n := drain(); n != 2 {
		t.Errorf("sends for a new notification after reactivation = %d, want 2", n)
	}
	want("after reactivation", states(after), sent)

	// Deactivated and reactivated without a drain in between.
	missed := notify(leaver)
	deactivate()
	audit()
	reactivate()
	if n := drain(); n != 0 {
		t.Errorf("sends for a delivery that waited through a deactivation = %d, want 0", n)
	}
	want("waited through a deactivation", states(missed), unsent)
	later := notify(leaver)
	drain()
	want("queued after that deactivation", states(later), sent)
}
