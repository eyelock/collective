package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// outboxEvent is one undrained row from outbox_events.
type outboxEvent struct {
	ID        string
	EventType string
	Payload   []byte
}

// outboxStore is the data-access seam for the drain loop (ADR-0030).
// drainOnce/handleEvent depend on this interface — not *pgxpool.Pool — so the
// loop + parse/insert orchestration is unit-testable with a fake. The SQL lives
// in pgxOutboxStore (moved verbatim from the former inline queries).
type outboxStore interface {
	PendingEvents(ctx context.Context) ([]outboxEvent, error)
	InsertInteraction(ctx context.Context, outboxID string, ev *eventPayload, occurredAt time.Time) error
	InsertDemandSignal(ctx context.Context, outboxID string, ev *demandPayload, occurredAt time.Time) error
	// InsertDiscussionMessageEvent lands a discussion.message event into the
	// notifier's fan-out feed (Phase 3 #4 / ADR-0051 §4).
	InsertDiscussionMessageEvent(ctx context.Context, outboxID string, ev *discussionMessagePayload, occurredAt time.Time) error
	// InsertLLMUsage lands one llm.usage event into the llm_usage ledger,
	// pricing it against the price book effective at occurred_at (ADR-0117).
	InsertLLMUsage(ctx context.Context, outboxID string, ev *llmUsagePayload, occurredAt time.Time) error
	MarkProcessed(ctx context.Context, id string) error
	// RecordFailure records a failed handle attempt (ADR-0129): increments
	// attempts, stores the error, and dead-letters the event (failed_at set) once
	// attempts reaches maxAttempts — so a poison event is bounded and visible,
	// never infinite-looped nor silently dropped. Returns the new attempt count
	// and whether this attempt crossed the dead-letter threshold.
	RecordFailure(ctx context.Context, id, errMsg string, maxAttempts int) (attempts int, deadLettered bool, err error)
	// IntegrityCounts returns the two silent-loss signals (ADR-0129): outbox
	// events dead-lettered, and processed llm.usage events that never reached the
	// llm_usage ledger (the Bug #1 symptom). Both 0 in steady state.
	IntegrityCounts(ctx context.Context) (deadLettered, unprojectedLLMUsage int64, err error)
	// PruneDemandSignals hard-deletes demand_signals with occurred_at < cutoff
	// (ADR-0035 retention). Returns the number of rows removed.
	PruneDemandSignals(ctx context.Context, cutoff time.Time) (int64, error)
	// PruneArchivedForums hard-deletes forums archived before cutoff with their
	// discussion tree + no-FK references (ADR-0090 retention). Returns the
	// number of forums removed.
	PruneArchivedForums(ctx context.Context, cutoff time.Time) (int64, error)
}

// The notifier and meter read interactions, and the notifier reads
// discussion_message_events, by a recorded_at watermark. That is safe only while
// one logger is their sole writer, inserting one row per autocommitted
// statement (ADR-0137).
//
// insertInteractionSQL is the interactions INSERT, with the D3 idempotency guard
// (ON CONFLICT (outbox_id) DO NOTHING). Hoisted to a const so the contract can be
// asserted in a unit test without a live DB (the SQL layer itself is exercised by
// E2E). The conflict target is the UNIQUE(outbox_id) index from migration
// 20260603182348.
const insertInteractionSQL = `
		INSERT INTO interactions (
			outbox_id, collective_id, caller_partner, agent_id, agent_name, owner_partner,
			engagement_level, status, request_payload, response_payload, occurred_at, is_test
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (outbox_id) DO NOTHING
	`

type pgxOutboxStore struct{ pool *pgxpool.Pool }

// pendingEventsSQL scans the drain queue: not-yet-processed AND not-dead-lettered
// (ADR-0129). Hoisted to a const so the failed_at exclusion can be asserted in a
// unit test without a live DB — a regression that drops it would re-process
// poison events forever. Matches the idx_outbox_pending partial index.
const pendingEventsSQL = `
		SELECT id::text, event_type, payload
		FROM outbox_events
		WHERE processed_at IS NULL AND failed_at IS NULL
		ORDER BY created_at
		LIMIT 100
	`

// recordFailureSQL increments the attempt counter, stores the error, and — in
// the same statement — dead-letters the event once attempts reaches maxAttempts
// (ADR-0129). The CASE keeps an already-set failed_at intact and only stamps it
// on the threshold crossing. processed_at is deliberately left untouched:
// "failed" must never masquerade as "succeeded".
const recordFailureSQL = `
		UPDATE outbox_events
		SET attempts = attempts + 1,
		    last_error = $2,
		    failed_at = CASE WHEN attempts + 1 >= $3 THEN now() ELSE failed_at END
		WHERE id = $1
		RETURNING attempts, (failed_at IS NOT NULL)
	`

// integrityCountsSQL reports the two silent-loss signals (ADR-0129) in one round
// trip: dead-lettered events, and processed llm.usage events with no llm_usage
// ledger row (the Bug #1 symptom — processed_at set, consumer='logger', 0 rows).
// A dead-lettered llm.usage event has processed_at NULL, so the two counts never
// double-count the same row.
const integrityCountsSQL = `
		SELECT
		  (SELECT count(*) FROM outbox_events WHERE failed_at IS NOT NULL),
		  (SELECT count(*) FROM outbox_events oe
		     WHERE oe.event_type = 'llm.usage'
		       AND oe.processed_at IS NOT NULL
		       AND NOT EXISTS (SELECT 1 FROM llm_usage lu WHERE lu.outbox_id = oe.id))
	`

func (s pgxOutboxStore) PendingEvents(ctx context.Context) ([]outboxEvent, error) {
	rows, err := s.pool.Query(ctx, pendingEventsSQL)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outboxEvent
	for rows.Next() {
		var e outboxEvent
		if err := rows.Scan(&e.ID, &e.EventType, &e.Payload); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s pgxOutboxStore) InsertInteraction(ctx context.Context, outboxID string, ev *eventPayload, occurredAt time.Time) error {
	// ON CONFLICT (outbox_id) DO NOTHING is the idempotency guard (D3): the logger
	// drains the outbox at-least-once, so re-processing an event must be a no-op
	// rather than a double-insert. Paired with the UNIQUE(outbox_id) index added in
	// migration 20260603182348.
	_, err := s.pool.Exec(ctx, insertInteractionSQL,
		outboxID, ev.CollectiveID, ev.CallerPartner, ev.AgentID, ev.AgentName, ev.OwnerPartner,
		ev.EngagementLevel, ev.Status, jsonOrNull(ev.RequestPayload), jsonOrNull(ev.ResponsePayload), occurredAt, ev.Test)
	return err
}

func (s pgxOutboxStore) InsertDemandSignal(ctx context.Context, outboxID string, ev *demandPayload, occurredAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO demand_signals (
			outbox_id, collective_id, caller_partner, query_text, signal_type, candidate_count, occurred_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, outboxID, ev.CollectiveID, ev.CallerPartner, ev.QueryText, ev.SignalType, ev.CandidateCount, occurredAt)
	return err
}

func (s pgxOutboxStore) InsertDiscussionMessageEvent(ctx context.Context, outboxID string, ev *discussionMessagePayload, occurredAt time.Time) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO discussion_message_events (
			outbox_id, collective_id, discussion_id, message_id, preview, recipients, occurred_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, outboxID, ev.CollectiveID, ev.DiscussionID, ev.MessageID, ev.Preview, jsonOrNull(ev.Recipients), occurredAt)
	return err
}

// insertLLMUsageSQL lands one ledger row, computing computed_cost from the
// price-book row effective at occurred_at (latest effective_from <= occurred_at
// for the vendor/model — ADR-0117 §3). No matching price row → cost 0,
// priced_at NULL (the "unpriced, flagged" case — never a fabricated figure).
// ON CONFLICT (outbox_id) DO NOTHING is the at-least-once idempotency guard.
//
// Model match is exact-OR-base-alias-prefix (ADR-0117 amendment 2026-06-23): the
// recorded model is what the vendor echoed, often a dated snapshot (Anthropic
// returns e.g. claude-haiku-4-5-20251001) while the price book is seeded with the
// undated base (claude-haiku-4-5). `$5 LIKE model || '-%'` lets the dated ID price
// off its base; the `-%` guard blocks false prefix hits (claude-haiku-45 ≠
// claude-haiku-4); ORDER BY puts an exact dated row first, then the longest
// (most-specific) base, then the newest effective rate.
const insertLLMUsageSQL = `
		INSERT INTO llm_usage (
			outbox_id, collective_id, source, vendor, model,
			input_tokens, cache_write_tokens, cache_read_tokens, output_tokens,
			computed_cost, currency, priced_at,
			interaction_id, caller_partner, agent_id, owner_partner, occurred_at, key_source,
			skill_id, eval_kind, routed_skill_id, routing_eval_id, routing_dial,
			counterfactual_vendor, counterfactual_model, counterfactual_output_tokens_est, counterfactual_output_estimator,
			payer, eval_run_id
		)
		SELECT
			$1, $2, $3, $4, $5,
			$6::bigint, $7::bigint, $8::bigint, $9::bigint,
			COALESCE((p.input_per_mtok*$6::bigint + p.cache_write_per_mtok*$7::bigint + p.cache_read_per_mtok*$8::bigint + p.output_per_mtok*$9::bigint) / 1000000.0, 0),
			COALESCE(p.currency, 'USD'),
			p.effective_from,
			$10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20,
			$21, $22, $23, $24,
			$25, $26
		FROM (SELECT 1) AS one
		LEFT JOIN LATERAL (
			SELECT input_per_mtok, cache_write_per_mtok, cache_read_per_mtok, output_per_mtok, currency, effective_from
			FROM llm_price_book
			WHERE vendor = $4
			  AND ($5 = model OR $5 LIKE model || '-%')
			  AND effective_from <= $14
			ORDER BY ($5 = model) DESC, length(model) DESC, effective_from DESC
			LIMIT 1
		) p ON true
		ON CONFLICT (outbox_id) DO NOTHING
	`

// nullableUUID maps an empty soft-reference id to SQL NULL — a uuid column
// rejects the empty string, and concierge-discovery rows carry no agent/owner
// (ADR-0117 §5).
func nullableUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s pgxOutboxStore) InsertLLMUsage(ctx context.Context, outboxID string, ev *llmUsagePayload, occurredAt time.Time) error {
	// key_source is NOT NULL CHECK IN (platform|collective|partner); an event
	// without it (legacy / pre-BYOK producer) defaults to the platform key.
	keySource := ev.KeySource
	if keySource == "" {
		keySource = "platform"
	}
	var counterfactualOutputTokensEst any
	if ev.CounterfactualOutputEstimator != "" {
		counterfactualOutputTokensEst = ev.CounterfactualOutputTokensEst
	}
	_, err := s.pool.Exec(ctx, insertLLMUsageSQL,
		outboxID, ev.CollectiveID, ev.Source, ev.Vendor, ev.Model,
		ev.InputTokens, ev.CacheWriteTokens, ev.CacheReadTokens, ev.OutputTokens,
		nullableUUID(ev.InteractionID), nullableUUID(ev.CallerPartner), nullableUUID(ev.AgentID), nullableUUID(ev.OwnerPartner),
		occurredAt, keySource, nullableUUID(ev.SkillID), nullableString(ev.EvalKind),
		nullableUUID(ev.RoutedSkillID), nullableUUID(ev.RoutingEvalID), nullableString(ev.RoutingDial),
		nullableString(ev.CounterfactualVendor), nullableString(ev.CounterfactualModel),
		counterfactualOutputTokensEst, nullableString(ev.CounterfactualOutputEstimator), nullableString(ev.Payer),
		nullableUUID(ev.EvalRunID))
	return err
}

// nullableString maps an empty optional string to SQL NULL.
func nullableString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s pgxOutboxStore) PruneDemandSignals(ctx context.Context, cutoff time.Time) (int64, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM demand_signals WHERE occurred_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// PruneArchivedForums hard-deletes forums archived before cutoff (ADR-0090),
// in ONE transaction: the FK graph cascades discussions → messages / labels /
// mutes (+ members); the four no-FK references are handled explicitly first —
// discussion-sourced tasks dissolve to standalone (the work outlives the
// room), the notification-feed projections and notifications for doomed
// discussions are deleted, and polymorphic bindings go for both scopes.
// Transition-log rows are deliberately kept (ids + kind words, no content).
func (s pgxOutboxStore) PruneArchivedForums(ctx context.Context, cutoff time.Time) (int64, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var forumIDs []string
	rows, err := tx.Query(ctx, `SELECT id::text FROM forums WHERE archived_at < $1`, cutoff)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		forumIDs = append(forumIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(forumIDs) == 0 {
		return 0, tx.Commit(ctx)
	}

	var discussionIDs []string
	rows, err = tx.Query(ctx, `SELECT id::text FROM discussions WHERE forum_id = ANY($1::uuid[])`, forumIDs)
	if err != nil {
		return 0, err
	}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		discussionIDs = append(discussionIDs, id)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}

	if len(discussionIDs) > 0 {
		// A source-anchored task admits only its source's parties (ADR-0087);
		// with the discussion gone it would lock forever. Dissolve to standalone.
		if _, err := tx.Exec(ctx, `
			UPDATE tickets SET source_kind = NULL, source_id = NULL
			WHERE source_kind = 'discussion' AND source_id = ANY($1::uuid[])
		`, discussionIDs); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM discussion_message_events WHERE discussion_id = ANY($1::uuid[])`,
			discussionIDs); err != nil {
			return 0, err
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM notifications WHERE subject_id = ANY($1::uuid[])`,
			discussionIDs); err != nil {
			return 0, err
		}
	}
	if _, err := tx.Exec(ctx, `
		DELETE FROM discussion_bindings
		WHERE (scope_type = 'forum' AND scope_id = ANY($1::uuid[]))
		   OR (scope_type = 'discussion' AND scope_id = ANY($2::uuid[]))
	`, forumIDs, discussionIDs); err != nil {
		return 0, err
	}

	tag, err := tx.Exec(ctx, `DELETE FROM forums WHERE id = ANY($1::uuid[])`, forumIDs)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), tx.Commit(ctx)
}

func (s pgxOutboxStore) MarkProcessed(ctx context.Context, id string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE outbox_events SET processed_at = now(), consumer = 'logger' WHERE id = $1
	`, id)
	return err
}

func (s pgxOutboxStore) RecordFailure(ctx context.Context, id, errMsg string, maxAttempts int) (int, bool, error) {
	var attempts int
	var deadLettered bool
	err := s.pool.QueryRow(ctx, recordFailureSQL, id, truncateError(errMsg), maxAttempts).Scan(&attempts, &deadLettered)
	return attempts, deadLettered, err
}

func (s pgxOutboxStore) IntegrityCounts(ctx context.Context) (int64, int64, error) {
	var deadLettered, unprojected int64
	err := s.pool.QueryRow(ctx, integrityCountsSQL).Scan(&deadLettered, &unprojected)
	return deadLettered, unprojected, err
}

// truncateError bounds last_error so a pathological error string can't bloat the
// row; the head carries the diagnostic signal (error type + first wrapped cause).
func truncateError(s string) string {
	const max = 1000
	if len(s) > max {
		return s[:max]
	}
	return s
}
