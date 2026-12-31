package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// D3 — the interactions INSERT carries the idempotency guard so an at-least-once
// re-drain is a no-op rather than a double-insert (UNIQUE(outbox_id) +
// ON CONFLICT DO NOTHING). The SQL layer is exercised by E2E; this guards the
// clause against silent regression at the seam.
func TestInsertInteractionSQLIsIdempotent(t *testing.T) {
	if !strings.Contains(insertInteractionSQL, "ON CONFLICT (outbox_id) DO NOTHING") {
		t.Errorf("interactions INSERT must carry ON CONFLICT (outbox_id) DO NOTHING:\n%s", insertInteractionSQL)
	}
}

// The price match must resolve a dated snapshot model ID (the Anthropic API
// echoes e.g. claude-haiku-4-5-20251001) against its undated base alias in the
// price book — otherwise the dated row prices at $0 with priced_at NULL. The
// behaviour is exercised end-to-end by E2E chapter 56; this guards the matching
// clause against a silent revert to exact-only, which is the bug being fixed.
func TestInsertLLMUsageSQLMatchesDatedModels(t *testing.T) {
	for _, want := range []string{
		// exact match OR the recorded model is the base alias plus a -suffix
		"$5 = model OR $5 LIKE model || '-%'",
		// exact wins, then the longest (most-specific) base, then newest rate
		"ORDER BY ($5 = model) DESC, length(model) DESC, effective_from DESC",
	} {
		if !strings.Contains(insertLLMUsageSQL, want) {
			t.Errorf("llm_usage pricing INSERT must carry %q for dated-model matching:\n%s", want, insertLLMUsageSQL)
		}
	}
}

// ADR-0159 slice 1 (issue #500) tripwire substrate: the llm_usage INSERT must
// carry the dispatch-trace columns so a routed dispatch's projection can
// assert routed_skill_id/routing_eval_id trace back to the exact authorizing
// skill_evals row.
func TestInsertLLMUsageSQLCarriesRoutingTraceColumns(t *testing.T) {
	for _, want := range []string{"routed_skill_id", "routing_eval_id", "routing_dial"} {
		if !strings.Contains(insertLLMUsageSQL, want) {
			t.Errorf("llm_usage INSERT must carry %q (ADR-0159 dispatch trace):\n%s", want, insertLLMUsageSQL)
		}
	}
}

// ADR-0159 §6 (issue #505) substrate: the llm_usage INSERT must carry the
// counterfactual columns a routed dispatch's projected saving is computed
// from — what the Static ladder would have resolved to, plus the estimated
// (and named) output-token count for that counterfactual model.
func TestInsertLLMUsageSQLCarriesCounterfactualColumns(t *testing.T) {
	for _, want := range []string{
		"counterfactual_vendor", "counterfactual_model",
		"counterfactual_output_tokens_est", "counterfactual_output_estimator",
	} {
		if !strings.Contains(insertLLMUsageSQL, want) {
			t.Errorf("llm_usage INSERT must carry %q (ADR-0159 §6 counterfactual):\n%s", want, insertLLMUsageSQL)
		}
	}
}

// The llm_usage INSERT must be idempotent: the at-least-once drain (and the
// reconcile that re-arms unprojected events) both rely on a re-insert being a
// no-op rather than a UNIQUE(outbox_id) violation.
func TestInsertLLMUsageSQLIsIdempotent(t *testing.T) {
	if !strings.Contains(insertLLMUsageSQL, "ON CONFLICT (outbox_id) DO NOTHING") {
		t.Errorf("llm_usage INSERT must carry ON CONFLICT (outbox_id) DO NOTHING:\n%s", insertLLMUsageSQL)
	}
}

// The drain queue must exclude dead-lettered events (ADR-0129) — without the
// failed_at predicate a poison event would re-enter the scan forever.
func TestPendingEventsSQLExcludesDeadLettered(t *testing.T) {
	if !strings.Contains(pendingEventsSQL, "processed_at IS NULL AND failed_at IS NULL") {
		t.Errorf("pending scan must exclude dead-lettered rows:\n%s", pendingEventsSQL)
	}
}

// RecordFailure must dead-letter on the attempts threshold and must NOT touch
// processed_at — a failed event must never read as succeeded.
func TestRecordFailureSQLContract(t *testing.T) {
	if !strings.Contains(recordFailureSQL, "attempts + 1 >= $3") {
		t.Errorf("recordFailureSQL must dead-letter at the maxAttempts threshold:\n%s", recordFailureSQL)
	}
	if strings.Contains(recordFailureSQL, "processed_at") {
		t.Errorf("recordFailureSQL must not touch processed_at:\n%s", recordFailureSQL)
	}
}

// The integrity query must look for processed llm.usage events with no ledger
// row — the exact Bug #1 symptom it exists to catch.
func TestIntegrityCountsSQLContract(t *testing.T) {
	for _, frag := range []string{"failed_at IS NOT NULL", "'llm.usage'", "processed_at IS NOT NULL", "llm_usage"} {
		if !strings.Contains(integrityCountsSQL, frag) {
			t.Errorf("integrityCountsSQL missing %q:\n%s", frag, integrityCountsSQL)
		}
	}
}

type insertCall struct {
	outboxID   string
	ev         *eventPayload
	occurredAt time.Time
}

type demandInsertCall struct {
	outboxID   string
	ev         *demandPayload
	occurredAt time.Time
}

type fakeOutboxStore struct {
	pending    []outboxEvent
	pendingErr error
	insertErr  error
	markErr    error

	inserts           []insertCall
	demandInserts     []demandInsertCall
	discussionInserts []discussionInsertCall
	llmUsageInserts   []llmUsageInsertCall
	marked            []string

	// retention sweep
	pruneCalls   int
	pruneCutoff  time.Time
	pruneRemoved int64
	pruneErr     error

	// forum retention sweep (ADR-0090)
	forumPruneCalls   int
	forumPruneCutoff  time.Time
	forumPruneRemoved int64
	forumPruneErr     error

	// failure recording / dead-letter (ADR-0129)
	failures      []failureCall
	failAttempts  map[string]int
	recordFailErr error

	// integrity sweep (ADR-0129)
	integrityDead        int64
	integrityUnprojected int64
	integrityErr         error
	integrityCalls       int
}

type failureCall struct {
	id          string
	errMsg      string
	maxAttempts int
}

func (f *fakeOutboxStore) PendingEvents(context.Context) ([]outboxEvent, error) {
	return f.pending, f.pendingErr
}
func (f *fakeOutboxStore) InsertInteraction(_ context.Context, outboxID string, ev *eventPayload, at time.Time) error {
	f.inserts = append(f.inserts, insertCall{outboxID, ev, at})
	return f.insertErr
}
func (f *fakeOutboxStore) InsertDemandSignal(_ context.Context, outboxID string, ev *demandPayload, at time.Time) error {
	f.demandInserts = append(f.demandInserts, demandInsertCall{outboxID, ev, at})
	return f.insertErr
}

type discussionInsertCall struct {
	outboxID string
	ev       *discussionMessagePayload
	at       time.Time
}

func (f *fakeOutboxStore) InsertDiscussionMessageEvent(_ context.Context, outboxID string, ev *discussionMessagePayload, at time.Time) error {
	f.discussionInserts = append(f.discussionInserts, discussionInsertCall{outboxID, ev, at})
	return f.insertErr
}

type llmUsageInsertCall struct {
	outboxID string
	ev       *llmUsagePayload
	at       time.Time
}

func (f *fakeOutboxStore) InsertLLMUsage(_ context.Context, outboxID string, ev *llmUsagePayload, at time.Time) error {
	f.llmUsageInserts = append(f.llmUsageInserts, llmUsageInsertCall{outboxID, ev, at})
	return f.insertErr
}
func (f *fakeOutboxStore) PruneDemandSignals(_ context.Context, cutoff time.Time) (int64, error) {
	f.pruneCalls++
	f.pruneCutoff = cutoff
	return f.pruneRemoved, f.pruneErr
}
func (f *fakeOutboxStore) PruneArchivedForums(_ context.Context, cutoff time.Time) (int64, error) {
	f.forumPruneCalls++
	f.forumPruneCutoff = cutoff
	return f.forumPruneRemoved, f.forumPruneErr
}

func (f *fakeOutboxStore) MarkProcessed(_ context.Context, id string) error {
	if f.markErr != nil {
		return f.markErr
	}
	f.marked = append(f.marked, id)
	return nil
}

func (f *fakeOutboxStore) RecordFailure(_ context.Context, id, errMsg string, maxAttempts int) (int, bool, error) {
	f.failures = append(f.failures, failureCall{id, errMsg, maxAttempts})
	if f.recordFailErr != nil {
		return 0, false, f.recordFailErr
	}
	if f.failAttempts == nil {
		f.failAttempts = map[string]int{}
	}
	f.failAttempts[id]++
	a := f.failAttempts[id]
	return a, a >= maxAttempts, nil
}

func (f *fakeOutboxStore) IntegrityCounts(context.Context) (int64, int64, error) {
	f.integrityCalls++
	return f.integrityDead, f.integrityUnprojected, f.integrityErr
}

func disLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

const validPayload = `{"outbox_id":"o1","collective_id":"c0","caller_partner":"p1","agent_id":"a1","status":"ok","engagement_level":"assistant","occurred_at":"2026-05-23T10:00:00Z"}`

const validDemandPayload = `{"outbox_id":"d1","collective_id":"c0","caller_partner":"p1","query_text":"legal advice on tax","signal_type":"probe-all-declined","candidate_count":2,"occurred_at":"2026-05-23T10:00:00Z"}`

const validLLMUsagePayload = `{"outbox_id":"u1","collective_id":"c0","source":"gateway","vendor":"anthropic","model":"claude-haiku-4-5","key_source":"platform","input_tokens":120,"output_tokens":45,"interaction_id":"i1","caller_partner":"p1","agent_id":"a1","owner_partner":"o1","occurred_at":"2026-05-23T10:00:00Z"}`

func TestHandleEvent(t *testing.T) {
	t.Run("unknown type skipped, no insert", func(t *testing.T) {
		f := &fakeOutboxStore{}
		if err := handleEvent(context.Background(), f, "o1", "system.ping", []byte(validPayload)); err != nil {
			t.Errorf("err = %v, want nil", err)
		}
		if len(f.inserts) != 0 {
			t.Errorf("expected no insert, got %d", len(f.inserts))
		}
	})
	t.Run("malformed payload errors, no insert", func(t *testing.T) {
		f := &fakeOutboxStore{}
		if err := handleEvent(context.Background(), f, "o1", "interaction.executed", []byte(`not json`)); err == nil {
			t.Error("expected error")
		}
		if len(f.inserts) != 0 {
			t.Error("malformed payload should not insert")
		}
	})
	t.Run("missing required fields errors", func(t *testing.T) {
		f := &fakeOutboxStore{}
		if err := handleEvent(context.Background(), f, "o1", "interaction.executed", []byte(`{}`)); err == nil {
			t.Error("expected error for missing fields")
		}
	})
	t.Run("valid event inserts with parsed time", func(t *testing.T) {
		f := &fakeOutboxStore{}
		if err := handleEvent(context.Background(), f, "o1", "interaction.executed", []byte(validPayload)); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(f.inserts) != 1 {
			t.Fatalf("expected 1 insert, got %d", len(f.inserts))
		}
		got := f.inserts[0]
		if got.outboxID != "o1" || got.ev.CollectiveID != "c0" {
			t.Errorf("insert args wrong: %+v", got)
		}
		want, _ := time.Parse(time.RFC3339Nano, "2026-05-23T10:00:00Z")
		if !got.occurredAt.Equal(want) {
			t.Errorf("occurredAt = %v, want %v", got.occurredAt, want)
		}
	})
	t.Run("bad occurred_at falls back to ~now", func(t *testing.T) {
		f := &fakeOutboxStore{}
		bad := `{"outbox_id":"o1","collective_id":"c0","caller_partner":"p1","agent_id":"a1","occurred_at":"not-a-time"}`
		if err := handleEvent(context.Background(), f, "o1", "interaction.executed", []byte(bad)); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(f.inserts) != 1 {
			t.Fatalf("expected 1 insert")
		}
		if time.Since(f.inserts[0].occurredAt) > time.Minute {
			t.Errorf("fallback occurredAt not ~now: %v", f.inserts[0].occurredAt)
		}
	})
	t.Run("propagates insert error", func(t *testing.T) {
		f := &fakeOutboxStore{insertErr: errors.New("constraint")}
		if err := handleEvent(context.Background(), f, "o1", "interaction.executed", []byte(validPayload)); err == nil {
			t.Error("expected insert error to propagate")
		}
	})
	t.Run("demand.unmatched routes to demand_signals, not interactions", func(t *testing.T) {
		f := &fakeOutboxStore{}
		if err := handleEvent(context.Background(), f, "d1", "demand.unmatched", []byte(validDemandPayload)); err != nil {
			t.Fatalf("err = %v", err)
		}
		if len(f.inserts) != 0 {
			t.Errorf("demand event must not insert an interaction, got %d", len(f.inserts))
		}
		if len(f.demandInserts) != 1 {
			t.Fatalf("expected 1 demand insert, got %d", len(f.demandInserts))
		}
		got := f.demandInserts[0]
		if got.outboxID != "d1" || got.ev.SignalType != "probe-all-declined" || got.ev.CandidateCount != 2 {
			t.Errorf("demand insert args wrong: %+v / %+v", got, got.ev)
		}
		want, _ := time.Parse(time.RFC3339Nano, "2026-05-23T10:00:00Z")
		if !got.occurredAt.Equal(want) {
			t.Errorf("occurredAt = %v, want %v", got.occurredAt, want)
		}
	})
	t.Run("demand.unmatched missing signal_type errors", func(t *testing.T) {
		f := &fakeOutboxStore{}
		bad := `{"outbox_id":"d1","collective_id":"c0","caller_partner":"p1","query_text":"legal advice"}`
		if err := handleEvent(context.Background(), f, "d1", "demand.unmatched", []byte(bad)); err == nil {
			t.Error("expected error for missing signal_type")
		}
		if len(f.demandInserts) != 0 {
			t.Error("invalid demand payload should not insert")
		}
	})
}

func TestSweepDemand(t *testing.T) {
	t.Run("prunes with a cutoff ~retentionDays in the past", func(t *testing.T) {
		f := &fakeOutboxStore{pruneRemoved: 3}
		sweepDemand(context.Background(), disLogger(), f, 90)
		if f.pruneCalls != 1 {
			t.Fatalf("pruneCalls = %d, want 1", f.pruneCalls)
		}
		want := time.Now().UTC().AddDate(0, 0, -90)
		if d := f.pruneCutoff.Sub(want); d > time.Minute || d < -time.Minute {
			t.Errorf("cutoff = %v, want ~%v (delta %v)", f.pruneCutoff, want, d)
		}
	})
	t.Run("swallows prune errors (logged, not fatal)", func(t *testing.T) {
		f := &fakeOutboxStore{pruneErr: errors.New("db down")}
		sweepDemand(context.Background(), disLogger(), f, 30) // must not panic
		if f.pruneCalls != 1 {
			t.Errorf("pruneCalls = %d, want 1", f.pruneCalls)
		}
	})
}

func TestStartDemandRetention(t *testing.T) {
	// Disabled via env so the spawned goroutine returns immediately (no leak).
	t.Setenv("DEMAND_RETENTION_DAYS", "0")
	f := &fakeOutboxStore{}
	startDemandRetention(context.Background(), disLogger(), f)
	// Give the goroutine a beat; with days=0 it no-ops, so nothing is pruned.
	time.Sleep(50 * time.Millisecond)
	if f.pruneCalls != 0 {
		t.Errorf("pruneCalls = %d, want 0 (retention disabled)", f.pruneCalls)
	}
}

func TestRunRetentionSweeps(t *testing.T) {
	t.Run("disabled (days<=0) returns without pruning", func(t *testing.T) {
		f := &fakeOutboxStore{}
		runRetentionSweeps(context.Background(), disLogger(), f, 0, 5)
		if f.pruneCalls != 0 {
			t.Errorf("pruneCalls = %d, want 0 when disabled", f.pruneCalls)
		}
	})
	t.Run("enabled: sweeps once at startup then stops on ctx cancel", func(t *testing.T) {
		f := &fakeOutboxStore{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // already cancelled → startup sweep runs, then the loop returns immediately
		done := make(chan struct{})
		go func() { runRetentionSweeps(ctx, disLogger(), f, 90, 3600); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("runRetentionSweeps did not return on cancelled ctx")
		}
		if f.pruneCalls < 1 {
			t.Errorf("expected at least the startup sweep, got %d", f.pruneCalls)
		}
	})
}

// --- archived-forum retention (ADR-0090) -------------------------------------

func TestSweepForums(t *testing.T) {
	t.Run("prunes with a cutoff ~retentionDays in the past", func(t *testing.T) {
		f := &fakeOutboxStore{forumPruneRemoved: 2}
		sweepForums(context.Background(), disLogger(), f, 180)
		if f.forumPruneCalls != 1 {
			t.Fatalf("forumPruneCalls = %d, want 1", f.forumPruneCalls)
		}
		want := time.Now().UTC().AddDate(0, 0, -180)
		if d := f.forumPruneCutoff.Sub(want); d > time.Minute || d < -time.Minute {
			t.Errorf("cutoff = %v, want ~%v (delta %v)", f.forumPruneCutoff, want, d)
		}
	})
	t.Run("swallows prune errors (logged, not fatal)", func(t *testing.T) {
		f := &fakeOutboxStore{forumPruneErr: errors.New("db down")}
		sweepForums(context.Background(), disLogger(), f, 180) // must not panic
		if f.forumPruneCalls != 1 {
			t.Errorf("forumPruneCalls = %d, want 1", f.forumPruneCalls)
		}
	})
}

func TestStartForumRetention(t *testing.T) {
	// Disabled via env so the spawned goroutine returns immediately (no leak).
	t.Setenv("FORUM_RETENTION_DAYS", "0")
	f := &fakeOutboxStore{}
	startForumRetention(context.Background(), disLogger(), f)
	time.Sleep(50 * time.Millisecond)
	if f.forumPruneCalls != 0 {
		t.Errorf("forumPruneCalls = %d, want 0 (retention disabled)", f.forumPruneCalls)
	}
}

func TestRunForumRetentionSweeps(t *testing.T) {
	t.Run("disabled (days<=0) returns without pruning", func(t *testing.T) {
		f := &fakeOutboxStore{}
		runForumRetentionSweeps(context.Background(), disLogger(), f, 0, 5)
		if f.forumPruneCalls != 0 {
			t.Errorf("forumPruneCalls = %d, want 0 when disabled", f.forumPruneCalls)
		}
	})
	t.Run("enabled: sweeps once at startup then stops on ctx cancel", func(t *testing.T) {
		f := &fakeOutboxStore{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		done := make(chan struct{})
		go func() { runForumRetentionSweeps(ctx, disLogger(), f, 180, 3600); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("runForumRetentionSweeps did not return on cancelled ctx")
		}
		if f.forumPruneCalls < 1 {
			t.Errorf("expected at least the startup sweep, got %d", f.forumPruneCalls)
		}
	})
}

// --- projection integrity sweep (ADR-0129) ----------------------------------

func TestSweepIntegrity(t *testing.T) {
	t.Run("clean state logs nothing, store queried once", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		f := &fakeOutboxStore{} // both counts 0
		sweepIntegrity(context.Background(), logger, f)
		if f.integrityCalls != 1 {
			t.Errorf("integrityCalls = %d, want 1", f.integrityCalls)
		}
		if buf.Len() != 0 {
			t.Errorf("a clean sweep must log nothing, got: %s", buf.String())
		}
	})
	t.Run("breach surfaces a WARN with both counts", func(t *testing.T) {
		var buf bytes.Buffer
		logger := slog.New(slog.NewTextHandler(&buf, nil))
		f := &fakeOutboxStore{integrityDead: 2, integrityUnprojected: 5}
		sweepIntegrity(context.Background(), logger, f)
		out := buf.String()
		for _, want := range []string{"integrity breach", "dead_lettered=2", "llm_usage_unprojected=5", "WARN"} {
			if !strings.Contains(out, want) {
				t.Errorf("breach log missing %q, got: %s", want, out)
			}
		}
	})
	t.Run("swallows query errors (logged, not fatal)", func(t *testing.T) {
		f := &fakeOutboxStore{integrityErr: errors.New("db down")}
		sweepIntegrity(context.Background(), disLogger(), f) // must not panic
		if f.integrityCalls != 1 {
			t.Errorf("integrityCalls = %d, want 1", f.integrityCalls)
		}
	})
}

func TestStartProjectionIntegrityCheck(t *testing.T) {
	// Disabled via env so the spawned goroutine returns immediately (no leak).
	t.Setenv("LOGGER_INTEGRITY_SWEEP_SECONDS", "0")
	f := &fakeOutboxStore{}
	startProjectionIntegrityCheck(context.Background(), disLogger(), f)
	time.Sleep(50 * time.Millisecond)
	if f.integrityCalls != 0 {
		t.Errorf("integrityCalls = %d, want 0 (sweep disabled)", f.integrityCalls)
	}
}

func TestRunIntegritySweeps(t *testing.T) {
	t.Run("disabled (secs<=0) returns without sweeping", func(t *testing.T) {
		f := &fakeOutboxStore{}
		runIntegritySweeps(context.Background(), disLogger(), f, 0)
		if f.integrityCalls != 0 {
			t.Errorf("integrityCalls = %d, want 0 when disabled", f.integrityCalls)
		}
	})
	t.Run("enabled: sweeps once at startup then stops on ctx cancel", func(t *testing.T) {
		f := &fakeOutboxStore{}
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		done := make(chan struct{})
		go func() { runIntegritySweeps(ctx, disLogger(), f, 3600); close(done) }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("runIntegritySweeps did not return on cancelled ctx")
		}
		if f.integrityCalls < 1 {
			t.Errorf("expected at least the startup sweep, got %d", f.integrityCalls)
		}
	})
}

func TestGetenvInt(t *testing.T) {
	const k = "DEMAND_RETENTION_TEST_KEY"
	t.Run("missing → default", func(t *testing.T) {
		_ = os.Unsetenv(k)
		if got := getenvInt(k, 90); got != 90 {
			t.Errorf("got %d, want 90", got)
		}
	})
	t.Run("valid → parsed", func(t *testing.T) {
		t.Setenv(k, "5")
		if got := getenvInt(k, 90); got != 5 {
			t.Errorf("got %d, want 5", got)
		}
	})
	t.Run("garbage → default", func(t *testing.T) {
		t.Setenv(k, "not-a-number")
		if got := getenvInt(k, 90); got != 90 {
			t.Errorf("got %d, want 90", got)
		}
	})
}

func TestDrainOnce(t *testing.T) {
	ev := func(id string, payload string) outboxEvent {
		return outboxEvent{ID: id, EventType: "interaction.executed", Payload: []byte(payload)}
	}

	t.Run("pending error short-circuits", func(t *testing.T) {
		f := &fakeOutboxStore{pendingErr: errors.New("query failed")}
		n, err := drainOnce(context.Background(), disLogger(), f, 5)
		if n != 0 || err == nil {
			t.Errorf("got (%d,%v), want (0, error)", n, err)
		}
	})
	t.Run("empty pending processes nothing", func(t *testing.T) {
		f := &fakeOutboxStore{}
		n, err := drainOnce(context.Background(), disLogger(), f, 5)
		if n != 0 || err != nil {
			t.Errorf("got (%d,%v), want (0,nil)", n, err)
		}
	})
	t.Run("all valid are handled and marked", func(t *testing.T) {
		f := &fakeOutboxStore{pending: []outboxEvent{ev("a", validPayload), ev("b", validPayload)}}
		n, err := drainOnce(context.Background(), disLogger(), f, 5)
		if n != 2 || err != nil {
			t.Errorf("got (%d,%v), want (2,nil)", n, err)
		}
		if len(f.marked) != 2 {
			t.Errorf("marked %d, want 2", len(f.marked))
		}
	})
	t.Run("a failing event records a failure and is NOT marked processed", func(t *testing.T) {
		f := &fakeOutboxStore{pending: []outboxEvent{
			{ID: "bad", EventType: "interaction.executed", Payload: []byte(`{}`)}, // missing fields
			ev("good", validPayload),
		}}
		n, err := drainOnce(context.Background(), disLogger(), f, 5)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if n != 1 {
			t.Errorf("processed = %d, want 1 (good only)", n)
		}
		if len(f.marked) != 1 || f.marked[0] != "good" {
			t.Errorf("marked = %v, want [good]", f.marked)
		}
		// The bad event must be recorded as a failure (so processed_at stays NULL
		// for retry), never silently dropped or marked processed.
		if len(f.failures) != 1 || f.failures[0].id != "bad" {
			t.Errorf("failures = %+v, want one for [bad]", f.failures)
		}
		if f.failures[0].maxAttempts != 5 {
			t.Errorf("maxAttempts passed through = %d, want 5", f.failures[0].maxAttempts)
		}
	})
	t.Run("poison event dead-letters at maxAttempts, never marked processed", func(t *testing.T) {
		bad := outboxEvent{ID: "poison", EventType: "interaction.executed", Payload: []byte(`{}`)}
		f := &fakeOutboxStore{pending: []outboxEvent{bad}}
		// maxAttempts=2: first drain records attempt 1 (retry), second dead-letters.
		_, _ = drainOnce(context.Background(), disLogger(), f, 2)
		f.pending = []outboxEvent{bad} // still pending after the first failure
		_, _ = drainOnce(context.Background(), disLogger(), f, 2)
		if f.failAttempts["poison"] != 2 {
			t.Errorf("attempts = %d, want 2", f.failAttempts["poison"])
		}
		if len(f.marked) != 0 {
			t.Errorf("a poison event must never be marked processed, got %v", f.marked)
		}
	})
	t.Run("valid llm.usage projects and is marked", func(t *testing.T) {
		f := &fakeOutboxStore{pending: []outboxEvent{
			{ID: "u1", EventType: "llm.usage", Payload: []byte(validLLMUsagePayload)},
		}}
		n, err := drainOnce(context.Background(), disLogger(), f, 5)
		if err != nil || n != 1 {
			t.Fatalf("got (%d,%v), want (1,nil)", n, err)
		}
		if len(f.llmUsageInserts) != 1 || f.llmUsageInserts[0].outboxID != "u1" {
			t.Errorf("llmUsageInserts = %+v, want one for u1", f.llmUsageInserts)
		}
		if len(f.inserts) != 0 {
			t.Errorf("llm.usage must not land an interaction, got %d", len(f.inserts))
		}
		if len(f.marked) != 1 || f.marked[0] != "u1" {
			t.Errorf("marked = %v, want [u1]", f.marked)
		}
		// A successful projection is never a failure.
		if len(f.failures) != 0 {
			t.Errorf("failures = %+v, want none", f.failures)
		}
	})
	t.Run("failing llm.usage insert records a failure, not processed", func(t *testing.T) {
		f := &fakeOutboxStore{
			pending:   []outboxEvent{{ID: "u2", EventType: "llm.usage", Payload: []byte(validLLMUsagePayload)}},
			insertErr: errors.New("fk violation: collective_id"),
		}
		n, err := drainOnce(context.Background(), disLogger(), f, 5)
		if err != nil {
			t.Fatalf("err = %v", err)
		}
		if n != 0 {
			t.Errorf("processed = %d, want 0 (insert failed)", n)
		}
		if len(f.marked) != 0 {
			t.Errorf("a failing insert must leave the event unmarked, got %v", f.marked)
		}
		if len(f.failures) != 1 || f.failures[0].id != "u2" {
			t.Errorf("failures = %+v, want one for [u2]", f.failures)
		}
	})
	t.Run("mark error means not counted", func(t *testing.T) {
		f := &fakeOutboxStore{pending: []outboxEvent{ev("a", validPayload)}, markErr: errors.New("mark failed")}
		n, _ := drainOnce(context.Background(), disLogger(), f, 5)
		if n != 0 {
			t.Errorf("processed = %d, want 0 (mark failed)", n)
		}
	})
}

// ADR-0156 §4: the record says who pays, and the ledger keeps it. Live-Postgres;
// opt-in: needs a migrated database in DEMO_SEED_DSN.
func TestInsertLLMUsageKeepsThePayer(t *testing.T) {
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
	var cid string
	if err := pool.QueryRow(ctx, `INSERT INTO collectives (slug, name)
		VALUES ('db-payer-' || gen_random_uuid()::text, 'db-payer') RETURNING id::text`).Scan(&cid); err != nil {
		t.Fatalf("insert collective: %v", err)
	}
	t.Cleanup(func() {
		for _, q := range []string{`DELETE FROM llm_usage WHERE collective_id = $1`, `DELETE FROM collectives WHERE id = $1`} {
			if _, err := pool.Exec(ctx, q, cid); err != nil {
				t.Errorf("%s: %v", q, err)
			}
		}
	})

	for _, payer := range []string{"collective", "member", ""} {
		var outboxID string
		if err := pool.QueryRow(ctx, `SELECT gen_random_uuid()::text`).Scan(&outboxID); err != nil {
			t.Fatalf("id: %v", err)
		}
		// The event as the gateway writes it.
		var ev llmUsagePayload
		if err := json.Unmarshal([]byte(`{"collective_id":"`+cid+`","source":"eval","vendor":"anthropic","model":"m","payer":"`+payer+`"}`), &ev); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if err := (pgxOutboxStore{pool: pool}).InsertLLMUsage(ctx, outboxID, &ev, time.Now()); err != nil {
			t.Fatalf("insert %q: %v", payer, err)
		}
		var got string
		if err := pool.QueryRow(ctx, `SELECT COALESCE(payer, '') FROM llm_usage WHERE outbox_id = $1`, outboxID).Scan(&got); err != nil {
			t.Fatalf("read: %v", err)
		}
		if got != payer {
			t.Errorf("payer = %q, want %q", got, payer)
		}
	}
}
