// Logger — outbox consumer that drains interaction events into the interaction_history table.
//
// Polls outbox_events WHERE processed_at IS NULL ORDER BY created_at LIMIT N,
// applies basic schema validation (NFR33), inserts into interactions, marks processed.
//
// Designed for at-least-once delivery — re-running over an already-processed event
// is safe: interactions.outbox_id is UNIQUE (migration 20260603182348) and the
// insert uses ON CONFLICT (outbox_id) DO NOTHING, so a re-processed event is a
// no-op rather than a double-insert (D3).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/libs/env"
)

type eventPayload struct {
	OutboxID        string          `json:"outbox_id"`
	CollectiveID    string          `json:"collective_id"`
	CallerPartner   string          `json:"caller_partner"`
	AgentID         string          `json:"agent_id"`
	AgentName       string          `json:"agent_name"`
	OwnerPartner    string          `json:"owner_partner"`
	EngagementLevel string          `json:"engagement_level"`
	Status          string          `json:"status"`
	RequestPayload  json.RawMessage `json:"request_payload"`
	ResponsePayload json.RawMessage `json:"response_payload"`
	OccurredAt      string          `json:"occurred_at"`
	// Test marks a test of the agent (ADR-0177 §4), which never counts as live use.
	Test bool `json:"test"`
}

// demandPayload is the demand.unmatched event the gateway emits for the
// Concierge's gap-awareness signals (Phase 3 #7 / ADR-0034). Distinct shape
// from eventPayload — a capability gap has no agent, so it lands in
// demand_signals, not interactions.
type demandPayload struct {
	OutboxID       string `json:"outbox_id"`
	CollectiveID   string `json:"collective_id"`
	CallerPartner  string `json:"caller_partner"`
	QueryText      string `json:"query_text"`
	SignalType     string `json:"signal_type"`
	CandidateCount int    `json:"candidate_count"`
	OccurredAt     string `json:"occurred_at"`
}

// discussionMessagePayload is the discussion.message event the gateway emits
// for every forum message (Phase 3 #4 / ADR-0051 §4). It projects into
// discussion_message_events — the notifier's fan-out feed — NOT interactions:
// a Partner-authored message has no agent, so it can't be an interaction. The
// gateway has already computed the recipient set; the logger just lands it.
type discussionMessagePayload struct {
	OutboxID     string          `json:"outbox_id"`
	CollectiveID string          `json:"collective_id"`
	DiscussionID string          `json:"discussion_id"`
	MessageID    string          `json:"message_id"`
	Preview      string          `json:"preview"`
	Recipients   json.RawMessage `json:"recipients"`
	OccurredAt   string          `json:"occurred_at"`
}

// llmUsagePayload is the llm.usage event (ADR-0117) — one LLM call's spend.
// Emitted by the gateway in-process and (later) the concierge via an internal
// endpoint; projected into the llm_usage ledger with a price-book cost. The
// subject ids are soft references (empty when absent — concierge discovery has
// no agent/owner), mapped to SQL NULL on insert.
type llmUsagePayload struct {
	OutboxID     string `json:"outbox_id"`
	CollectiveID string `json:"collective_id"`
	Source       string `json:"source"`
	Vendor       string `json:"vendor"`
	Model        string `json:"model"`
	// KeySource: which key paid the vendor (ADR-0119 §3) — platform|collective|
	// partner. Empty (pre-BYOK / legacy events) → 'platform' at insert.
	KeySource        string `json:"key_source"`
	InputTokens      int64  `json:"input_tokens"`
	CacheWriteTokens int64  `json:"cache_write_tokens"`
	CacheReadTokens  int64  `json:"cache_read_tokens"`
	OutputTokens     int64  `json:"output_tokens"`
	InteractionID    string `json:"interaction_id"`
	CallerPartner    string `json:"caller_partner"`
	AgentID          string `json:"agent_id"`
	OwnerPartner     string `json:"owner_partner"`
	OccurredAt       string `json:"occurred_at"`
	// SkillID/EvalKind (ADR-0146 §amends 0117/0118) are set only on source=eval
	// events — they let the Gold spend cap query "how much has THIS skill's
	// Gold runs cost this month" without conflating it with Bronze/Silver spend
	// the Partner separately clicked for. Empty for every non-eval event.
	SkillID  string `json:"skill_id,omitempty"`
	EvalKind string `json:"eval_kind,omitempty"`
	// Payer (ADR-0156 §4) says who pays for a call of an eval run a member
	// started: member|collective. Empty for every other event.
	Payer string `json:"payer,omitempty"`
	// EvalRunID names the eval run a call belongs to, which is how the run's
	// actual cost is read back. Empty for every other event.
	EvalRunID string `json:"eval_run_id,omitempty"`
	// RoutedSkillID/RoutingEvalID/RoutingDial (ADR-0159 slice 1, issue #500) —
	// the dispatch trace the ADR's tripwire requires: set ONLY when the
	// skill-routing resolver tier actually chose the model for this dispatch.
	// Empty on every non-routed event (zero shape change for today's path).
	RoutedSkillID string `json:"routed_skill_id,omitempty"`
	RoutingEvalID string `json:"routing_eval_id,omitempty"`
	RoutingDial   string `json:"routing_dial,omitempty"`
	// CounterfactualVendor/Model/OutputTokensEst/OutputEstimator (ADR-0159 §6,
	// issue #505) — the projected-saving substrate: what the Static ladder
	// would have resolved to, and the estimated+named output-token count for
	// that counterfactual model. Set only alongside RoutedSkillID.
	CounterfactualVendor          string `json:"counterfactual_vendor,omitempty"`
	CounterfactualModel           string `json:"counterfactual_model,omitempty"`
	CounterfactualOutputTokensEst int64  `json:"counterfactual_output_tokens_est,omitempty"`
	CounterfactualOutputEstimator string `json:"counterfactual_output_estimator,omitempty"`
}

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	dbURL := getenv("DATABASE_URL", "postgres://collective:dev@localhost:5432/collective?sslmode=disable")
	pollIntervalMS := 500
	// Bounded retry before dead-letter (ADR-0129): a poison event burns this many
	// failed handle attempts, then failed_at is stamped and the event drops out of
	// the pending scan — visible, never infinite-looped.
	maxAttempts := getenvInt("LOGGER_MAX_ATTEMPTS", 5)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pool, err := pgxpool.New(ctx, dbURL)
	if err != nil {
		logger.Error("postgres connect failed", "err", err)
		os.Exit(1)
	}
	defer pool.Close()
	if err := pool.Ping(ctx); err != nil {
		logger.Error("postgres ping failed", "err", err)
		os.Exit(1)
	}

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)

	// dead_letter:true + max_attempts mark this as an ADR-0129 build — a quick way
	// to confirm a running logger is the dead-letter-aware binary, not a stale one
	// (the `air` stale-build gotcha) when diagnosing a metering miss.
	logger.Info("logger starting", "poll_ms", pollIntervalMS, "max_attempts", maxAttempts, "dead_letter", true)

	// Demand-signal retention (ADR-0035) — config + sweep loop, on its own goroutine.
	startDemandRetention(ctx, logger, pgxOutboxStore{pool: pool})

	// Archived-forum retention (ADR-0090) — the pattern's second tenant.
	startForumRetention(ctx, logger, pgxOutboxStore{pool: pool})

	// Projection-integrity sweep (ADR-0129) — surfaces silent metering loss.
	startProjectionIntegrityCheck(ctx, logger, pgxOutboxStore{pool: pool})

	ticker := time.NewTicker(time.Duration(pollIntervalMS) * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-stop:
			logger.Info("logger shutting down")
			return
		case <-ticker.C:
			n, err := drainOnce(ctx, logger, pgxOutboxStore{pool: pool}, maxAttempts)
			if err != nil {
				logger.Error("drain failed", "err", err)
				continue
			}
			if n > 0 {
				logger.Info("drained batch", "events", n)
			}
		}
	}
}

func drainOnce(ctx context.Context, logger *slog.Logger, store outboxStore, maxAttempts int) (int, error) {
	pending, err := store.PendingEvents(ctx)
	if err != nil {
		return 0, err
	}
	processed := 0
	for _, r := range pending {
		if err := handleEvent(ctx, store, r.ID, r.EventType, r.Payload); err != nil {
			// Record the failure rather than silently re-queueing forever (ADR-0129).
			// MarkProcessed is NOT called: processed_at stays NULL so a transient
			// failure retries, while a poison event dead-letters at maxAttempts.
			attempts, deadLettered, ferr := store.RecordFailure(ctx, r.ID, err.Error(), maxAttempts)
			switch {
			case ferr != nil:
				logger.Error("record failure failed", "id", r.ID, "err", ferr)
			case deadLettered:
				logger.Error("event dead-lettered", "id", r.ID, "type", r.EventType, "attempts", attempts, "err", err)
			default:
				logger.Warn("handle event failed; will retry", "id", r.ID, "type", r.EventType, "attempts", attempts, "err", err)
			}
			continue
		}
		if err := store.MarkProcessed(ctx, r.ID); err != nil {
			logger.Error("mark processed failed", "id", r.ID, "err", err)
			continue
		}
		processed++
	}
	return processed, nil
}

// ParseResult is what parseEvent returns: either a Skipped event (unknown type,
// safe to mark processed), an Err (malformed — caller decides whether to retry
// or dead-letter), or a populated Event ready to be inserted.
type ParseResult struct {
	Skipped bool
	Err     error
	Event   *eventPayload
	// Demand is populated for demand.unmatched events instead of Event —
	// they project into demand_signals, not interactions.
	Demand *demandPayload
	// DiscussionMessage is populated for discussion.message events — they
	// project into discussion_message_events (the notifier's fan-out feed).
	DiscussionMessage *discussionMessagePayload
	// LLMUsage is populated for llm.usage events — they project into the
	// llm_usage ledger (ADR-0117), not interactions.
	LLMUsage *llmUsagePayload
}

// parseEvent validates an outbox event payload. Pure function — no DB, no I/O.
// See main_test.go for the table of cases.
func parseEvent(eventType string, payloadJSON []byte) ParseResult {
	switch eventType {
	case "interaction.executed", "interaction.denied":
		var ev eventPayload
		if err := json.Unmarshal(payloadJSON, &ev); err != nil {
			return ParseResult{Err: fmt.Errorf("payload unmarshal: %w", err)}
		}
		if ev.OutboxID == "" || ev.CollectiveID == "" || ev.CallerPartner == "" || ev.AgentID == "" {
			return ParseResult{Err: errors.New("missing required event fields")}
		}
		return ParseResult{Event: &ev}
	case "demand.unmatched":
		var ev demandPayload
		if err := json.Unmarshal(payloadJSON, &ev); err != nil {
			return ParseResult{Err: fmt.Errorf("payload unmarshal: %w", err)}
		}
		if ev.OutboxID == "" || ev.CollectiveID == "" || ev.CallerPartner == "" || ev.QueryText == "" || ev.SignalType == "" {
			return ParseResult{Err: errors.New("missing required demand fields")}
		}
		return ParseResult{Demand: &ev}
	case "discussion.message":
		var ev discussionMessagePayload
		if err := json.Unmarshal(payloadJSON, &ev); err != nil {
			return ParseResult{Err: fmt.Errorf("payload unmarshal: %w", err)}
		}
		if ev.OutboxID == "" || ev.CollectiveID == "" || ev.DiscussionID == "" || ev.MessageID == "" {
			return ParseResult{Err: errors.New("missing required discussion fields")}
		}
		return ParseResult{DiscussionMessage: &ev}
	case "llm.usage":
		var ev llmUsagePayload
		if err := json.Unmarshal(payloadJSON, &ev); err != nil {
			return ParseResult{Err: fmt.Errorf("payload unmarshal: %w", err)}
		}
		if ev.OutboxID == "" || ev.CollectiveID == "" || ev.Vendor == "" || ev.Model == "" {
			return ParseResult{Err: errors.New("missing required llm.usage fields")}
		}
		return ParseResult{LLMUsage: &ev}
	default:
		// Unknown event types are skipped (idempotent — they stay processed and don't error out the loop).
		return ParseResult{Skipped: true}
	}
}

func handleEvent(ctx context.Context, store outboxStore, outboxID, eventType string, payloadJSON []byte) error {
	r := parseEvent(eventType, payloadJSON)
	if r.Skipped {
		return nil
	}
	if r.Err != nil {
		return r.Err
	}
	if r.Demand != nil {
		occurredAt := parseOccurredAt(r.Demand.OccurredAt)
		return store.InsertDemandSignal(ctx, outboxID, r.Demand, occurredAt)
	}
	if r.DiscussionMessage != nil {
		occurredAt := parseOccurredAt(r.DiscussionMessage.OccurredAt)
		return store.InsertDiscussionMessageEvent(ctx, outboxID, r.DiscussionMessage, occurredAt)
	}
	if r.LLMUsage != nil {
		return store.InsertLLMUsage(ctx, outboxID, r.LLMUsage, parseOccurredAt(r.LLMUsage.OccurredAt))
	}
	ev := r.Event
	return store.InsertInteraction(ctx, outboxID, ev, parseOccurredAt(ev.OccurredAt))
}

// parseOccurredAt parses an RFC3339Nano timestamp, falling back to now() if
// upstream sent something unexpected.
func parseOccurredAt(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Now().UTC()
	}
	return t
}

func jsonOrNull(b json.RawMessage) any {
	if len(b) == 0 {
		return nil
	}
	return b
}

func getenv(k, def string) string {
	return env.Get(k, def)
}

// getenvInt reads an integer env var, falling back to def on missing/unparseable.
func getenvInt(k string, def int) int {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return def
	}
	return n
}

// pgx is exposed here to ensure it's pulled in by go mod tidy even if unused in main paths.
var _ = pgx.Tx(nil)
