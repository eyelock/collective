package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test: two booking events committed in the opposite order to
// their recorded_at are each notified, once. recorded_at is the transaction's
// start, so the event of the transaction that began first and committed last
// carries the earlier time. Also covers an event that was notified without
// being marked, as during an upgrade: it is not notified a second time.
// Opt-in: needs a migrated database in DEMO_SEED_DSN with no notifier running
// on it.
func TestProjectSchedule_EventsCommittedOutOfOrder(t *testing.T) {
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
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	project := func() int {
		t.Helper()
		n, err := projectScheduleOnce(ctx, logger, pool)
		if err != nil {
			t.Fatalf("project: %v", err)
		}
		return n
	}

	if err := ensureCheckpoint(ctx, pool); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	for project() > 0 {
	}

	cid := id(`SELECT id::text FROM collectives WHERE slug='c0'`)
	// Cleanups run last-in first-out: rows are removed before what they point at.
	bookee := id(`INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, 'schedule-bookee', 'schedule-bookee') RETURNING id::text`, cid)
	t.Cleanup(func() { exec(`DELETE FROM partners WHERE id=$1`, bookee) })
	integration := id(`INSERT INTO integrations (collective_id, owner_scope, kind, display_name, credentials_encrypted, credentials_iv)
		VALUES ($1, 'collective', 'email', 'schedule-test', '\x00', '\x00') RETURNING id::text`, cid)
	t.Cleanup(func() { exec(`DELETE FROM integrations WHERE id=$1`, integration) })
	route := id(`INSERT INTO delivery_routes (collective_id, recipient_id, adapter, integration_id, address)
		VALUES ($1, $2, 'email', $3, 'bookee@schedule.test') RETURNING id::text`, cid, bookee, integration)
	t.Cleanup(func() { exec(`DELETE FROM delivery_routes WHERE id=$1`, route) })
	t.Cleanup(func() {
		exec(`DELETE FROM notifications WHERE recipient_id=$1`, bookee)
		exec(`DELETE FROM schedule_events WHERE recipient_partner_id=$1`, bookee)
	})

	// The gateway's insert: recorded_at is left to its default.
	const event = `INSERT INTO schedule_events (collective_id, booking_id, event_type, recipient_partner_id, preview)
		VALUES ($1, $2, 'hold', $3, 'hold')`
	startedFirst := id(`SELECT gen_random_uuid()::text`)
	startedSecond := id(`SELECT gen_random_uuid()::text`)

	tx, err := pool.Begin(ctx)
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	t.Cleanup(func() { _ = tx.Rollback(ctx) })
	if _, err := tx.Exec(ctx, event, cid, startedFirst, bookee); err != nil {
		t.Fatalf("first event: %v", err)
	}
	exec(event, cid, startedSecond, bookee)

	if n := project(); n != 1 {
		t.Fatalf("with one event committed: emitted %d, want 1", n)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatalf("commit: %v", err)
	}
	if n := project(); n != 1 {
		t.Errorf("event committed after a later one was read: emitted %d, want 1", n)
	}
	if n := project(); n != 0 {
		t.Errorf("third pass: emitted %d, want 0", n)
	}

	check := func(step string) {
		t.Helper()
		for name, booking := range map[string]string{"started first": startedFirst, "started second": startedSecond} {
			if n := id(`SELECT count(*)::text FROM notifications WHERE subject_id=$1`, booking); n != "1" {
				t.Errorf("%s: %s: notifications = %s, want 1", step, name, n)
			}
			if n := id(`SELECT count(*)::text FROM channel_deliveries d
				JOIN notifications n ON n.id = d.notification_id WHERE n.subject_id=$1`, booking); n != "1" {
				t.Errorf("%s: %s: deliveries = %s, want 1", step, name, n)
			}
		}
	}
	check("after both commits")

	// The previous notifier, still running after the migration, writes the
	// notifications but not the marks: the rows are read again.
	exec(`UPDATE schedule_events SET notified_at = NULL WHERE recipient_partner_id=$1`, bookee)
	if n := project(); n != 0 {
		t.Errorf("events read again: emitted %d, want 0", n)
	}
	check("after reading again")
	if n := id(`SELECT count(*)::text FROM schedule_events WHERE recipient_partner_id=$1 AND notified_at IS NULL`, bookee); n != "0" {
		t.Errorf("events left unmarked = %s, want 0", n)
	}
}
