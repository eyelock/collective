package review

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// rowScanner is satisfied by both pgx.Row and pgx.Rows. Deliberately
// duplicated per moved domain (ticket_store.go, package main, keeps its own
// copy) — a generic helper type with zero domain content, cheaper to
// duplicate than to share (ADR-0179 Stage 0 analysis).
type rowScanner interface {
	Scan(dest ...any) error
}

// nullIfEmpty maps "" → nil so the optional/nullable columns store SQL NULL.
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

// reviewSummarySelect is the shared SELECT + joins for review thread summaries.
// Callers append their own WHERE / ORDER clauses. Identical projection across
// inbox, list, and get.
const reviewSummarySelect = `
	SELECT t.id::text, t.asker_partner::text, pa.username,
	       t.target_partner::text, pt.username,
	       t.agent_id::text, a.name,
	       t.topic, t.status, t.opened_at, t.last_activity_at, t.resolved_at,
	       (SELECT COUNT(*) FROM review_turns WHERE thread_id = t.id),
	       COALESCE(t.source_kind, ''), COALESCE(t.source_id, ''),
	       COALESCE((SELECT author_partner::text FROM review_turns WHERE thread_id = t.id
	                 ORDER BY posted_at DESC LIMIT 1), '')
	FROM review_threads t
	JOIN partners pa ON pa.id = t.asker_partner
	JOIN partners pt ON pt.id = t.target_partner
	JOIN agents   a  ON a.id  = t.agent_id`

// scanReviewSummary scans one summary row and formats its timestamps.
func scanReviewSummary(sc rowScanner) (ReviewThreadSummary, error) {
	var v ReviewThreadSummary
	var openedAt, lastActivity time.Time
	var resolvedAt *time.Time
	if err := sc.Scan(&v.ID, &v.AskerPartner, &v.AskerUsername, &v.TargetPartner, &v.TargetUsername,
		&v.AgentID, &v.AgentName, &v.Topic, &v.Status, &openedAt, &lastActivity, &resolvedAt, &v.TurnCount,
		&v.SourceKind, &v.SourceID, &v.LastTurnAuthor); err != nil {
		return ReviewThreadSummary{}, err
	}
	v.OpenedAt = openedAt.UTC().Format(time.RFC3339)
	v.LastActivityAt = lastActivity.UTC().Format(time.RFC3339)
	if resolvedAt != nil {
		v.ResolvedAt = resolvedAt.UTC().Format(time.RFC3339)
	}
	return v, nil
}

func (s PgxStore) OpenThread(ctx context.Context, t ThreadInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO review_threads
		  (id, collective_id, asker_partner, target_partner, agent_id, topic, outbox_id,
		   source_kind, source_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, t.ThreadID, t.CollectiveID, t.AskerPartner, t.TargetPartner, t.AgentID, t.Topic, t.OutboxID,
		nullIfEmpty(t.SourceKind), nullIfEmpty(t.SourceID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO review_turns (id, collective_id, thread_id, author_partner, body, outbox_id)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, t.TurnID, t.CollectiveID, t.ThreadID, t.AskerPartner, t.Body, t.OutboxID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, t.OutboxID, t.CollectiveID, "interaction.executed", payloadJSON); err != nil {
		return err
	}
	// The handoff transition (agent→human), recorded atomically with the thread
	// it created — the dial turned because this rung came into being.
	if t.Transition != nil {
		tr := t.Transition
		if _, err := tx.Exec(ctx, `
			INSERT INTO collaboration_transitions
			  (collective_id, from_kind, from_id, to_kind, to_id, dial,
			   from_value, to_value, actor_kind, actor_id, reason)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		`, tr.CollectiveID, tr.FromKind, tr.FromID,
			nullIfEmpty(tr.ToKind), nullIfEmpty(tr.ToID), tr.Dial,
			tr.FromValue, tr.ToValue, tr.ActorKind, nullIfEmpty(tr.ActorID), tr.Reason); err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

func (s PgxStore) LoadThreadForTurn(ctx context.Context, collectiveID, threadID string) (asker, target, agentID, status string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT asker_partner::text, target_partner::text, agent_id::text, status
		FROM review_threads WHERE collective_id = $1 AND id = $2
	`, collectiveID, threadID).Scan(&asker, &target, &agentID, &status)
	return
}

func (s PgxStore) PostTurn(ctx context.Context, collectiveID, threadID, turnID, authorPartner, body, outboxID string, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO review_turns (id, collective_id, thread_id, author_partner, body, outbox_id)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, turnID, collectiveID, threadID, authorPartner, body, outboxID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE review_threads SET last_activity_at = now() WHERE id = $1`, threadID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "interaction.executed", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) LoadThreadForResolve(ctx context.Context, collectiveID, threadID string) (asker, target, agentID, agentName, status string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT t.asker_partner::text, t.target_partner::text, t.agent_id::text,
		       a.name, t.status
		FROM review_threads t
		JOIN agents a ON a.id = t.agent_id
		WHERE t.collective_id = $1 AND t.id = $2
	`, collectiveID, threadID).Scan(&asker, &target, &agentID, &agentName, &status)
	return
}

func (s PgxStore) ResolveThread(ctx context.Context, collectiveID, threadID, resolvedBy, outboxID string, payloadJSON []byte) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `
		UPDATE review_threads
		SET status='resolved', resolved_at=now(), resolved_by=$1, last_activity_at=now()
		WHERE collective_id = $2 AND id = $3 AND status = 'open'
	`, resolvedBy, collectiveID, threadID)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		// Lost the race — already resolved/expired. Don't emit the outbox event.
		return 0, nil
	}
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)`,
		outboxID, collectiveID, "interaction.executed", payloadJSON); err != nil {
		return 0, err
	}
	if err := tx.Commit(ctx); err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) ListReviews(ctx context.Context, collectiveID, partnerID, statusFilter string, limit, offset int) ([]ReviewThreadSummary, error) {
	sql := reviewSummarySelect + `
		WHERE t.collective_id = $1
		  AND (t.asker_partner = $2 OR t.target_partner = $2)`
	args := []any{collectiveID, partnerID}
	if statusFilter != "" {
		sql += fmt.Sprintf(" AND t.status = $%d", len(args)+1)
		args = append(args, statusFilter)
	}
	sql += fmt.Sprintf(" ORDER BY t.last_activity_at DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	args = append(args, limit, offset)
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReviewThreadSummary{}
	for rows.Next() {
		v, err := scanReviewSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) GetReview(ctx context.Context, collectiveID, threadID string) (ReviewThreadSummary, error) {
	row := s.Pool.QueryRow(ctx, reviewSummarySelect+` WHERE t.collective_id = $1 AND t.id = $2`, collectiveID, threadID)
	return scanReviewSummary(row)
}

func (s PgxStore) ListTurns(ctx context.Context, threadID string) ([]TurnView, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT t.id::text, t.author_partner::text, p.username, t.body, t.posted_at
		FROM review_turns t
		JOIN partners p ON p.id = t.author_partner
		WHERE t.thread_id = $1
		ORDER BY t.posted_at
	`, threadID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	turns := []TurnView{}
	for rows.Next() {
		var t TurnView
		var postedAt time.Time
		if err := rows.Scan(&t.ID, &t.AuthorPartner, &t.AuthorUsername, &t.Body, &postedAt); err != nil {
			return nil, err
		}
		t.PostedAt = postedAt.UTC().Format(time.RFC3339)
		turns = append(turns, t)
	}
	return turns, rows.Err()
}

func (s PgxStore) ListInboxReviews(ctx context.Context, collectiveID, partnerID string, includeAll bool) ([]ReviewThreadSummary, error) {
	scopeSQL := `AND t.target_partner = $2`
	if includeAll {
		scopeSQL = `AND (t.target_partner = $2 OR t.asker_partner = $2)`
	}
	// ADR-0074 slice 3 — the deepest rung wins. A review that has graduated to a
	// consultancy (a depth-transition out of it) is hidden from the inbox-backed
	// stream; the consultancy is the row that now carries the collaboration. One
	// indexed NOT EXISTS, no per-row round-trip.
	rows, err := s.Pool.Query(ctx, reviewSummarySelect+`
		WHERE t.collective_id = $1 AND t.status = 'open'
		  `+scopeSQL+`
		  AND NOT EXISTS (
		    SELECT 1 FROM collaboration_transitions ct
		    WHERE ct.collective_id = t.collective_id
		      AND ct.from_kind = 'review'
		      AND ct.from_id = t.id::text
		      AND ct.to_id IS NOT NULL
		  )
		ORDER BY t.last_activity_at DESC LIMIT 200`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReviewThreadSummary{}
	for rows.Next() {
		v, err := scanReviewSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) InsertConsultancyIntent(ctx context.Context, collectiveID, askerPartner string, agentID, expectedValue *string, useCase string) (string, error) {
	var intentID string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO consultancy_intent (collective_id, asker_partner, agent_id, use_case, expected_value)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text
	`, collectiveID, askerPartner, agentID, useCase, expectedValue).Scan(&intentID)
	return intentID, err
}
