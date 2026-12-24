package schedule

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/outbound"
)

// beforeFirstInsert runs fn once, as the first busy interval is about to be
// inserted: the write is under way and not yet committed.
type beforeFirstInsert struct {
	once sync.Once
	fn   func()
}

func (h *beforeFirstInsert) TraceQueryStart(ctx context.Context, _ *pgx.Conn, q pgx.TraceQueryStartData) context.Context {
	if h.fn != nil && strings.Contains(q.SQL, "INSERT INTO external_busy_intervals") {
		h.once.Do(h.fn)
	}
	return ctx
}

func (h *beforeFirstInsert) TraceQueryEnd(context.Context, *pgx.Conn, pgx.TraceQueryEndData) {}

// Live-Postgres test of a calendar check against a disconnect of the same
// calendar. Opt-in: needs a migrated, seeded database in DEMO_SEED_DSN.
func TestPollCalendarIntegration_DisconnectDuringCheck(t *testing.T) {
	dsn := os.Getenv("DEMO_SEED_DSN")
	if dsn == "" {
		t.Skip("DEMO_SEED_DSN not set — skipping live-DB test")
	}
	t.Setenv(outbound.AllowedHostsEnv, "127.0.0.1")
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	t.Cleanup(pool.Close)

	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := pool.Exec(ctx, sql, args...); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
	}
	var collectiveID, workspaceID, partnerID string
	if err := pool.QueryRow(ctx, `SELECT id::text FROM collectives WHERE slug = 'c0'`).Scan(&collectiveID); err != nil {
		t.Fatalf("find collective: %v", err)
	}
	name := "cal-disconnect-" + uuid.NewString()[:8]
	if err := pool.QueryRow(ctx, `INSERT INTO workspaces (collective_id, slug, display_name) VALUES ($1, $2, $2) RETURNING id::text`,
		collectiveID, name).Scan(&workspaceID); err != nil {
		t.Fatalf("insert workspace: %v", err)
	}
	if err := pool.QueryRow(ctx, `INSERT INTO partners (collective_id, username, display_name) VALUES ($1, $2, $2) RETURNING id::text`,
		collectiveID, name).Scan(&partnerID); err != nil {
		t.Fatalf("insert partner: %v", err)
	}
	t.Cleanup(func() {
		exec(`DELETE FROM integrations WHERE partner_id = $1`, partnerID)
		exec(`DELETE FROM partners WHERE id = $1`, partnerID)
		exec(`DELETE FROM workspaces WHERE id = $1`, workspaceID)
	})

	// The credentials are blank: the check is handed its feed address directly.
	// The IV is still a whole one, so that another test listing every calendar in
	// this database can fail to decrypt the row and skip it.
	connect := func() string {
		t.Helper()
		var id string
		if err := pool.QueryRow(ctx, `
			INSERT INTO integrations (collective_id, partner_id, workspace_id, kind, display_name, credentials_encrypted, credentials_iv)
			VALUES ($1, $2, $3, 'ical', $4, ''::bytea, $5) RETURNING id::text`,
			collectiveID, partnerID, workspaceID, uuid.NewString(), make([]byte, 12)).Scan(&id); err != nil {
			t.Fatalf("insert integration: %v", err)
		}
		return id
	}
	// The same two statements, in the same order, as the delete handler.
	disconnect := func(id string) {
		if _, err := pool.Exec(ctx, `DELETE FROM integrations WHERE collective_id = $1 AND id = $2::uuid`, collectiveID, id); err != nil {
			t.Errorf("disconnect: %v", err)
		}
		if err := (PgxStore{Pool: pool}).PurgeExternalBusyIntervals(ctx, collectiveID, partnerID, "ical:"+id); err != nil {
			t.Errorf("purge: %v", err)
		}
	}
	remaining := func(id string) int {
		t.Helper()
		var n int
		if err := pool.QueryRow(ctx, `SELECT count(*) FROM external_busy_intervals WHERE source = $1`, "ical:"+id).Scan(&n); err != nil {
			t.Fatalf("count: %v", err)
		}
		return n
	}
	// poll runs one check of the calendar, calling duringFetch while the feed
	// is being fetched and duringWrite while its busy times are being written.
	poll := func(id string, duringFetch, duringWrite func()) *fakePartnerIntegrations {
		t.Helper()
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if duringFetch != nil {
				duringFetch()
			}
			_, _ = w.Write([]byte(fixtureICS()))
		}))
		defer srv.Close()
		cfg, err := pgxpool.ParseConfig(dsn)
		if err != nil {
			t.Fatalf("parse dsn: %v", err)
		}
		cfg.ConnConfig.Tracer = &beforeFirstInsert{fn: duringWrite}
		writer, err := pgxpool.NewWithConfig(ctx, cfg)
		if err != nil {
			t.Fatalf("connect: %v", err)
		}
		defer writer.Close()
		d, _ := depsFor(PgxStore{Pool: writer})
		pi := &fakePartnerIntegrations{}
		d.PartnerIntegrations = pi
		row := icalRow(srv.URL)
		row.ID, row.CollectiveID, row.PartnerID = id, collectiveID, partnerID
		d.pollCalendarIntegration(ctx, row)
		return pi
	}

	t.Run("connected", func(t *testing.T) {
		id := connect()
		for range 2 {
			if pi := poll(id, nil, nil); !pi.lastRecordPollOK {
				t.Errorf("expected a successful check to be recorded")
			}
		}
		if n := remaining(id); n != 1 {
			t.Errorf("busy intervals = %d, want 1", n)
		}
		disconnect(id)
		if n := remaining(id); n != 0 {
			t.Errorf("busy intervals after disconnect = %d, want 0", n)
		}
	})

	t.Run("disconnected between fetch and write", func(t *testing.T) {
		id := connect()
		poll(id, nil, nil)
		pi := poll(id, func() { disconnect(id) }, nil)
		if n := remaining(id); n != 0 {
			t.Errorf("busy intervals after disconnect = %d, want 0", n)
		}
		if pi.lastRecordPollID != "" {
			t.Errorf("expected no result recorded for a disconnected calendar")
		}
	})

	t.Run("disconnected during the write", func(t *testing.T) {
		id := connect()
		done := make(chan struct{})
		started := false
		poll(id, nil, func() {
			started = true
			go func() {
				defer close(done)
				disconnect(id)
			}()
			// Give the disconnect time to finish, or to block on the write.
			select {
			case <-done:
			case <-time.After(time.Second):
			}
		})
		if !started {
			t.Fatal("the write was never reached")
		}
		<-done
		if n := remaining(id); n != 0 {
			t.Errorf("busy intervals after disconnect = %d, want 0", n)
		}
	})
}
