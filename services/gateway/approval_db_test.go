package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/apitypes"
	"github.com/eyelock/collective/services/gateway/internal/outbox"
	"github.com/eyelock/collective/services/gateway/internal/pending"
)

// heldRuntime is a Partner runtime that holds its first run until released.
type heldRuntime struct {
	runs             atomic.Int32
	started, release chan struct{}
}

func (h *heldRuntime) Invoke(context.Context, string, invokeRequest, time.Duration) (invokeResponse, string, error) {
	if h.runs.Add(1) == 1 {
		close(h.started)
		<-h.release
	}
	return invokeResponse{
		Result: map[string]any{"answer": "ok"},
		Usage:  invokeUsage{Model: "m", InputTokens: 10, OutputTokens: 2},
	}, "ok", nil
}

// gateDB is a gated agent in a live database, with the gateway's real stores.
type gateDB struct {
	s                                 *server
	pool                              *pgxpool.Pool
	cid, owner, caller, agentID, name string
}

func newGateDB(t *testing.T) *gateDB {
	t.Helper()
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
	g := &gateDB{pool: pool, name: "db-gate-" + strconv.FormatInt(time.Now().UnixNano(), 36)}
	one := func(dst *string, q string, args ...any) {
		t.Helper()
		if err := pool.QueryRow(ctx, q, args...).Scan(dst); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	one(&g.cid, `SELECT id::text FROM collectives WHERE slug = 'c0'`)
	one(&g.owner, `SELECT id::text FROM partners WHERE collective_id = $1 ORDER BY username LIMIT 1`, g.cid)
	one(&g.caller, `SELECT id::text FROM partners WHERE collective_id = $1 ORDER BY username DESC LIMIT 1`, g.cid)
	var workspace string
	one(&workspace, `INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $2) RETURNING id::text`, g.cid, g.name)
	one(&g.agentID, `INSERT INTO agents (collective_id, workspace_id, owner_partner, name, classification,
		  system_prompt, response_field, runtime_url)
		VALUES ($1, $2, $3, $4, 'assistant', 'p', 'answer', 'http://x') RETURNING id::text`,
		g.cid, workspace, g.owner, g.name)
	t.Cleanup(func() {
		for _, q := range []string{
			`DELETE FROM pending_interactions WHERE agent_id = $1`,
			`DELETE FROM outbox_events WHERE payload->>'agent_id' = $1::text`,
			`DELETE FROM agents WHERE id = $1`,
		} {
			if _, err := pool.Exec(ctx, q, g.agentID); err != nil {
				t.Errorf("cleanup: %v", err)
			}
		}
		if _, err := pool.Exec(ctx, `DELETE FROM workspaces WHERE id = $1`, workspace); err != nil {
			t.Errorf("cleanup: %v", err)
		}
	})
	g.s = &server{
		logger:      discardLogger(),
		collectives: fakeResolver{id: g.cid},
		pending:     pending.PgxStore{Pool: pool},
		outbox:      outbox.PgxStore{Pool: pool},
		llm:         nopLLM,
	}
	return g
}

func (g *gateDB) park(t *testing.T) string {
	t.Helper()
	id, _, err := g.s.park(context.Background(), g.cid,
		registryAgent{ID: g.agentID, Name: g.name, OwnerPartner: g.owner, ResponseField: "answer", RuntimeURL: "http://x"},
		g.caller, apitypes.InteractRequest{EngagementLevel: "assistant", Payload: json.RawMessage(`{"message":"hi"}`)})
	if err != nil {
		t.Fatalf("park: %v", err)
	}
	return id
}

func (g *gateDB) count(t *testing.T, query string, args ...any) int {
	t.Helper()
	var n int
	if err := g.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	return n
}

// outcomes counts the events that say how a parked interaction ended.
func (g *gateDB) outcomes(t *testing.T, pendingID string) int {
	t.Helper()
	return g.count(t, `SELECT count(*) FROM outbox_events
		WHERE event_type = 'interaction.executed' AND payload->'response_payload'->>'pending_id' = $1
		  AND payload->>'status' <> 'pending_approval'`, pendingID)
}

func (g *gateDB) usageRows(t *testing.T) int {
	t.Helper()
	return g.count(t, `SELECT count(*) FROM outbox_events
		WHERE event_type = 'llm.usage' AND payload->>'agent_id' = $1`, g.agentID)
}

// Live-Postgres test: a decision made while an approved run is under way is
// refused, the agent runs once, and the run is recorded and metered. Opt-in:
// needs a migrated, seeded database in DEMO_SEED_DSN.
func TestApproveInteraction_DecisionDuringTheRunIsRefused(t *testing.T) {
	for _, verb := range []string{"stop", "approve"} {
		t.Run("then "+verb, func(t *testing.T) {
			g := newGateDB(t)
			rt := &heldRuntime{started: make(chan struct{}), release: make(chan struct{})}
			g.s.runtime = rt
			id := g.park(t)
			decide := func(verb string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				r := ctxReq(http.MethodPost, "/v1/interactions/"+id+"/"+verb, "", g.owner, vSlug, map[string]string{"id": id})
				if verb == "stop" {
					g.s.handleStopInteraction(rec, r)
				} else {
					g.s.handleApproveInteraction(rec, r)
				}
				return rec
			}

			first := make(chan *httptest.ResponseRecorder, 1)
			go func() { first <- decide("approve") }()
			<-rt.started
			during := decide(verb)
			close(rt.release)
			ran := <-first

			if during.Code != http.StatusConflict {
				t.Errorf("%s during the run = %d %s, want 409", verb, during.Code, during.Body)
			}
			if ran.Code != http.StatusOK {
				t.Errorf("approve = %d %s, want 200", ran.Code, ran.Body)
			}
			if n := rt.runs.Load(); n != 1 {
				t.Errorf("runs = %d, want 1", n)
			}
			if n := g.usageRows(t); n != 1 {
				t.Errorf("usage rows = %d, want the one run metered once", n)
			}
			if n := g.outcomes(t, id); n != 1 {
				t.Errorf("outcomes = %d, want 1", n)
			}
		})
	}
}

// Live-Postgres test: each transition of a parked interaction applies only from
// the state it starts in, and a refused one emits no event.
func TestPendingStore_TransitionsAreGuarded(t *testing.T) {
	g := newGateDB(t)
	ctx := context.Background()
	id := g.park(t)
	rows := func(want int64) func(int64, error) {
		return func(got int64, err error) {
			t.Helper()
			if err != nil {
				t.Fatal(err)
			}
			if got != want {
				t.Errorf("rows = %d, want %d", got, want)
			}
		}
	}
	event := func() (string, []byte) {
		return uuid.NewString(), []byte(`{"status":"ok","response_payload":{"pending_id":"` + id + `"}}`)
	}

	rows(1)(g.s.pending.Claim(ctx, g.cid, id, g.owner))
	rows(0)(g.s.pending.Claim(ctx, g.cid, id, g.owner))

	outboxID, payload := event()
	rows(0)(g.s.pending.Stop(ctx, g.cid, id, g.owner, outboxID, payload))
	if n := g.outcomes(t, id); n != 0 {
		t.Errorf("outcomes after a refused stop = %d, want 0", n)
	}

	outboxID, payload = event()
	rows(1)(g.s.pending.RecordResult(ctx, g.cid, id, outboxID, payload))
	outboxID, payload = event()
	rows(0)(g.s.pending.RecordResult(ctx, g.cid, id, outboxID, payload))
	if n := g.outcomes(t, id); n != 1 {
		t.Errorf("outcomes = %d, want 1", n)
	}
}

// Live-Postgres test: a run a gateway lost is recorded once, and a run that may
// still be under way is left alone. Opt-in: needs a migrated, seeded database in
// DEMO_SEED_DSN.
func TestSweepLostApprovals(t *testing.T) {
	g := newGateDB(t)
	ctx := context.Background()
	claim := func(age time.Duration) string {
		t.Helper()
		id := g.park(t)
		if n, err := g.s.pending.Claim(ctx, g.cid, id, g.owner); err != nil || n != 1 {
			t.Fatalf("claim = %d, %v", n, err)
		}
		if _, err := g.pool.Exec(ctx, `UPDATE pending_interactions
			SET decided_at = now() - make_interval(secs => $1) WHERE id = $2`, age.Seconds(), id); err != nil {
			t.Fatalf("age the claim: %v", err)
		}
		return id
	}
	lost := claim(approvalRunLostAfter + time.Minute)
	running := claim(approvalRunLostAfter - time.Minute)

	for range 2 {
		if err := g.s.sweepLostApprovals(ctx); err != nil {
			t.Fatalf("sweep: %v", err)
		}
	}

	if n := g.outcomes(t, lost); n != 1 {
		t.Errorf("lost run has %d outcomes, want 1", n)
	}
	if n := g.count(t, `SELECT count(*) FROM outbox_events o JOIN pending_interactions p ON p.result_outbox_id = o.id
		WHERE p.id = $1 AND o.payload->>'status' = 'cancelled' AND o.payload->>'caller_partner' = $2`, lost, g.caller); n != 1 {
		t.Errorf("lost run: %d cancelled records for the caller, want 1", n)
	}
	if n := g.outcomes(t, running); n != 0 {
		t.Errorf("running run has %d outcomes, want none", n)
	}
	if n := g.usageRows(t); n != 0 {
		t.Errorf("usage rows = %d, want none for a lost run", n)
	}
}
