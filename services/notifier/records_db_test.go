package main

import (
	"context"
	"log/slog"
	"os"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Live-Postgres test that a record which cannot be stored is skipped and the
// rest of the batch is delivered. Opt-in: needs a migrated database in
// DEMO_SEED_DSN with no notifier running on it.
func TestProjections_SkipARecordThatCannotBeStored(t *testing.T) {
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
	owner := id(`INSERT INTO partners (collective_id, username, display_name)
		VALUES ($1, 'record-owner', 'record-owner') RETURNING id::text`, cid)
	agent := id(`SELECT gen_random_uuid()::text`)
	t.Cleanup(func() {
		exec(`DELETE FROM notifications WHERE recipient_id=$1`, owner)
		exec(`DELETE FROM interactions WHERE owner_partner=$1`, owner)
		exec(`DELETE FROM partners WHERE id=$1`, owner)
	})
	exec(`INSERT INTO notifier_checkpoint (consumer, last_recorded_at) VALUES ($1, now())
		ON CONFLICT (consumer) DO UPDATE SET last_recorded_at = now()`, consumerName)

	record := func(questionID string) {
		t.Helper()
		exec(`INSERT INTO interactions (outbox_id, collective_id, engagement_level, status,
				caller_partner, owner_partner, agent_id, agent_name, request_payload, response_payload, occurred_at, recorded_at)
			VALUES (gen_random_uuid(), $1, 'question', 'ok', $2, $2, $3, 'record-agent',
				'{"question":"q"}', jsonb_build_object('question_id', $4::text), now(), clock_timestamp())`,
			cid, owner, agent, questionID)
	}
	good := id(`SELECT gen_random_uuid()::text`)
	record("not-an-id")
	record(good)

	before := skippedRecords.Load()
	n, err := projectOnce(ctx, slog.Default(), pool)
	if err != nil {
		t.Fatalf("projectOnce: %v", err)
	}
	if n != 1 || skippedRecords.Load()-before != 1 {
		t.Fatalf("emitted %d, skipped %d; want 1 and 1", n, skippedRecords.Load()-before)
	}
	if got := id(`SELECT subject_id::text FROM notifications WHERE recipient_id=$1`, owner); got != good {
		t.Fatalf("subject %s, want %s", got, good)
	}
	if n, err := projectOnce(ctx, slog.Default(), pool); err != nil || n != 0 {
		t.Fatalf("second pass: %d, %v", n, err)
	}
}
