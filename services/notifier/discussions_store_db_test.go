package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// afterFeedRead runs once, right after the projection has read its batch from
// discussion_message_events and before anything else it does.
type afterFeedRead struct {
	run func()
}

type feedReadKey struct{}

func (a *afterFeedRead) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, feedReadKey{}, strings.Contains(d.SQL, "JOIN discussions d"))
}

func (a *afterFeedRead) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if isFeed, _ := ctx.Value(feedReadKey{}).(bool); isFeed && a.run != nil {
		run := a.run
		a.run = nil
		run()
	}
}

// Live-Postgres test: an event the logger commits while a pass is under way is
// projected by a later pass, not skipped. Opt-in: needs a migrated database in
// DEMO_SEED_DSN with no notifier running on it.
func TestProjectDiscussions_EventArrivingDuringAPass(t *testing.T) {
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
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatalf("config: %v", err)
	}
	tracer := &afterFeedRead{}
	cfg.ConnConfig.Tracer = tracer
	traced, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatalf("connect traced: %v", err)
	}
	t.Cleanup(traced.Close)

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

	if err := ensureCheckpoint(ctx, pool); err != nil {
		t.Fatalf("checkpoint: %v", err)
	}
	exec(`UPDATE notifier_checkpoint SET last_recorded_at = now() WHERE consumer = $1`, discussionConsumerName)

	cid := id(`SELECT id::text FROM collectives WHERE slug='c0'`)
	partner := id(`SELECT id::text FROM partners WHERE collective_id=$1 LIMIT 1`, cid)
	discussion := id(`INSERT INTO discussions (collective_id, forum_id, topic, started_by)
		VALUES ($1, (SELECT id FROM forums WHERE collective_id=$1 LIMIT 1), 'during a pass', $2)
		RETURNING id::text`, cid, partner)
	t.Cleanup(func() {
		exec(`DELETE FROM notifications WHERE subject_id=$1`, discussion)
		exec(`DELETE FROM discussion_message_events WHERE discussion_id=$1`, discussion)
		exec(`DELETE FROM discussions WHERE id=$1`, discussion)
	})

	tracer.run = func() {
		exec(`INSERT INTO discussion_message_events
			  (collective_id, outbox_id, discussion_id, message_id, recipients, occurred_at)
			VALUES ($1, gen_random_uuid(), $2, gen_random_uuid(),
			  jsonb_build_array(jsonb_build_object('partner_id', $3::text, 'type', 'mention')), now())`,
			cid, discussion, partner)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	for range 2 {
		if _, err := projectDiscussionsOnce(ctx, logger, traced); err != nil {
			t.Fatalf("project: %v", err)
		}
	}
	if tracer.run != nil {
		t.Fatal("the event was never inserted: the feed read was not seen")
	}
	if n := id(`SELECT count(*)::text FROM notifications WHERE subject_id=$1`, discussion); n != "1" {
		t.Errorf("notifications for an event that arrived during a pass = %s; want 1", n)
	}
}
