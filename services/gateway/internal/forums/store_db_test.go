package forums

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// pauseAfterBegin holds the first transaction on its pool just after it begins,
// which is when now() is fixed for everything it writes.
type pauseAfterBegin struct {
	paused, resume chan struct{}
	done           bool
}

type beginKey struct{}

func (p *pauseAfterBegin) TraceQueryStart(ctx context.Context, _ *pgx.Conn, d pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, beginKey{}, d.SQL == "begin")
}

func (p *pauseAfterBegin) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	if isBegin, _ := ctx.Value(beginKey{}).(bool); isBegin && !p.done {
		p.done = true
		close(p.paused)
		<-p.resume
	}
}

// Live-Postgres test: an open discussion gets every message from its live
// update, however two posts made at nearly the same time interleave. Opt-in:
// needs a migrated database in DEMO_SEED_DSN.
func TestPostMessage_LiveUpdateSeesConcurrentPosts(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	t.Cleanup(cancel)

	newPool := func(t *testing.T, name string, tracer pgx.QueryTracer) *pgxpool.Pool {
		t.Helper()
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("config: %v", err)
		}
		cfg.ConnConfig.RuntimeParams["application_name"] = name
		cfg.ConnConfig.Tracer = tracer
		pool, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		t.Cleanup(pool.Close)
		return pool
	}

	// check runs one interleaving. hold stops the first post part-way and
	// returns how to let it go.
	check := func(t *testing.T, tracer pgx.QueryTracer, hold func(t *testing.T, pool *pgxpool.Pool, post func(), m MessageInsert) (release func())) {
		pool := newPool(t, "live-update-test", nil)
		slowName, fastName := "slow-"+uuid.NewString(), "fast-"+uuid.NewString()
		slow := PgxStore{Pool: newPool(t, slowName, tracer)}
		fast := PgxStore{Pool: newPool(t, fastName, nil)}
		store := PgxStore{Pool: pool}

		var cid, forum, partner string
		if err := pool.QueryRow(ctx, `
			SELECT c.id::text, f.id::text, p.id::text FROM collectives c
			JOIN forums f ON f.collective_id = c.id
			JOIN partners p ON p.collective_id = c.id
			WHERE c.slug = 'c0' LIMIT 1`).Scan(&cid, &forum, &partner); err != nil {
			t.Fatalf("seed rows: %v", err)
		}
		opener := DiscussionInsert{
			DiscussionID: uuid.NewString(), MessageID: uuid.NewString(), OutboxID: uuid.NewString(),
			CollectiveID: cid, ForumID: forum, Topic: "live update", StartedBy: partner, Body: "opener",
		}
		if err := store.StartDiscussion(ctx, opener, []byte(`{}`)); err != nil {
			t.Fatalf("start discussion: %v", err)
		}
		message := func(body string) MessageInsert {
			return MessageInsert{
				MessageID: uuid.NewString(), OutboxID: uuid.NewString(), CollectiveID: cid,
				DiscussionID: opener.DiscussionID, AuthorPartner: partner, Body: body,
			}
		}
		first, second := message("first"), message("second")
		t.Cleanup(func() {
			bg := context.Background()
			_, _ = pool.Exec(bg, `DELETE FROM discussions WHERE id = $1`, opener.DiscussionID)
			_, _ = pool.Exec(bg, `DELETE FROM outbox_events WHERE id = ANY($1)`,
				[]string{opener.OutboxID, first.OutboxID, second.OutboxID})
		})

		// The page: what it shows, and the cursor it polls with, taken from the
		// newest message as the discussion handler does.
		shown := map[string]int{}
		cursor := ""
		liveUpdate := func() {
			t.Helper()
			msgs, _, err := store.ListMessages(ctx, opener.DiscussionID, cursor, "", 50)
			if err != nil {
				t.Fatalf("list messages: %v", err)
			}
			for _, m := range msgs {
				shown[m.ID]++
				cursor = m.postedAt.Format(time.RFC3339Nano)
			}
		}
		liveUpdate()

		start := func(s PgxStore, m MessageInsert) <-chan error {
			done := make(chan error, 1)
			go func() { done <- s.PostMessage(ctx, m, []byte(`{}`)) }()
			return done
		}
		var firstDone <-chan error
		release := hold(t, pool, func() { firstDone = start(slow, first) }, first)
		secondDone := start(fast, second)

		// Read once the second post has committed, or is waiting for the first.
		var secondErr error
		for finished := false; !finished; {
			select {
			case secondErr = <-secondDone:
				secondDone = nil
				finished = true
			case <-time.After(10 * time.Millisecond):
				finished = waitingOnLock(ctx, t, pool, fastName)
			}
		}
		liveUpdate()

		release()
		if err := <-firstDone; err != nil {
			t.Fatalf("first post: %v", err)
		}
		if secondDone != nil {
			secondErr = <-secondDone
		}
		if secondErr != nil {
			t.Fatalf("second post: %v", secondErr)
		}
		liveUpdate()

		for name, id := range map[string]string{"opener": opener.MessageID, "first": first.MessageID, "second": second.MessageID} {
			if shown[id] != 1 {
				t.Errorf("%s message shown %d times; want 1", name, shown[id])
			}
		}
	}

	t.Run("first post held after its transaction begins", func(t *testing.T) {
		tracer := &pauseAfterBegin{paused: make(chan struct{}), resume: make(chan struct{})}
		check(t, tracer, func(_ *testing.T, _ *pgxpool.Pool, post func(), _ MessageInsert) func() {
			post()
			<-tracer.paused
			return func() { close(tracer.resume) }
		})
	})

	t.Run("first post held while inserting its message", func(t *testing.T) {
		check(t, nil, func(t *testing.T, pool *pgxpool.Pool, post func(), m MessageInsert) func() {
			// An uncommitted row with the same ID makes the post's insert wait.
			blocker, err := pool.Begin(ctx)
			if err != nil {
				t.Fatalf("begin blocker: %v", err)
			}
			t.Cleanup(func() { _ = blocker.Rollback(context.Background()) })
			if _, err := blocker.Exec(ctx, `
				INSERT INTO discussion_messages (id, collective_id, discussion_id, author_partner, body, outbox_id)
				VALUES ($1, $2, $3, $4, 'blocker', gen_random_uuid())`,
				m.MessageID, m.CollectiveID, m.DiscussionID, m.AuthorPartner); err != nil {
				t.Fatalf("blocker: %v", err)
			}
			blockerPID := blocker.Conn().PgConn().PID()
			post()
			for blocked := 0; blocked == 0; time.Sleep(10 * time.Millisecond) {
				if err := pool.QueryRow(ctx,
					`SELECT count(*) FROM pg_stat_activity WHERE $1 = ANY(pg_blocking_pids(pid))`,
					int32(blockerPID)).Scan(&blocked); err != nil {
					t.Fatalf("watch blocker: %v", err)
				}
			}
			return func() {
				if err := blocker.Rollback(ctx); err != nil {
					t.Fatalf("rollback blocker: %v", err)
				}
			}
		})
	})
}

func waitingOnLock(ctx context.Context, t *testing.T, pool *pgxpool.Pool, app string) bool {
	t.Helper()
	var waiting bool
	if err := pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM pg_stat_activity WHERE application_name = $1 AND wait_event_type = 'Lock')`,
		app).Scan(&waiting); err != nil {
		t.Fatalf("watch %s: %v", app, err)
	}
	return waiting
}
