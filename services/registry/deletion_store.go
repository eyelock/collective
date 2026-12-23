package main

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type DeletionRequest struct {
	ID           string  `json:"id"`
	Scope        string  `json:"scope"`
	Status       string  `json:"status"`
	DeletedCount *int    `json:"deleted_count,omitempty"`
	ErrorMsg     *string `json:"error_msg,omitempty"`
	// Seconds-grain UTC RFC3339 — the receipt renders verbatim in the web UI.
	RequestedAt string `json:"requested_at"`
	ProcessedAt string `json:"processed_at,omitempty"`
}

type deletionStore interface {
	Create(ctx context.Context, cid, partnerID, scope string) (string, error)
	List(ctx context.Context, cid, partnerID string) ([]DeletionRequest, error)
	ClaimPending(ctx context.Context) (string, string, string, error)
	// Purge hard-deletes the caller's interaction history in one transaction
	// and returns the interaction count for the receipt.
	Purge(ctx context.Context, cid, partnerID string) (int, error)
	MarkCompleted(ctx context.Context, id string, deletedCount int) error
	MarkFailed(ctx context.Context, id, errMsg string) error
}

type pgxDeletionStore struct{ pool *pgxpool.Pool }

func (s pgxDeletionStore) Create(ctx context.Context, cid, partnerID, scope string) (string, error) {
	var id string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO deletion_requests (collective_id, partner_id, scope)
		VALUES ($1, $2, $3)
		RETURNING id::text
	`, cid, partnerID, scope).Scan(&id)
	return id, err
}

func (s pgxDeletionStore) List(ctx context.Context, cid, partnerID string) ([]DeletionRequest, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, scope, status, deleted_count, error_msg, requested_at, processed_at
		FROM deletion_requests
		WHERE collective_id = $1 AND partner_id = $2
		ORDER BY requested_at DESC
	`, cid, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []DeletionRequest
	for rows.Next() {
		var d DeletionRequest
		var requestedAt time.Time
		var processedAt *time.Time
		if err := rows.Scan(&d.ID, &d.Scope, &d.Status, &d.DeletedCount, &d.ErrorMsg, &requestedAt, &processedAt); err != nil {
			return nil, err
		}
		d.RequestedAt = requestedAt.UTC().Format(time.RFC3339)
		if processedAt != nil {
			d.ProcessedAt = processedAt.UTC().Format(time.RFC3339)
		}
		out = append(out, d)
	}
	if out == nil {
		out = []DeletionRequest{}
	}
	return out, nil
}

// Purge is the FR76 erasure transaction (ADR-0057): interactions, the outbox
// events that backed them, notifications derived from them, the caller's
// approval-gate rows, and usage aggregates. E2E-owned seam — exercised by T36.
func (s pgxDeletionStore) Purge(ctx context.Context, cid, partnerID string) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// Count interactions to be deleted (the receipt's deleted_count).
	var interactionCount int
	if err := tx.QueryRow(ctx, `
		SELECT COUNT(*) FROM interactions WHERE collective_id = $1 AND caller_partner = $2
	`, cid, partnerID).Scan(&interactionCount); err != nil {
		return 0, fmt.Errorf("count interactions: %w", err)
	}

	// Delete notifications derived from those interactions (FR76: "all
	// downstream consumers"). Targets only rows whose subject is one of the
	// erased interactions — the backing outbox event, the question id, or the
	// ask conversation id — plus the caller's approval-gate rows. Notifications
	// about preserved narrative records (review threads, engagements, forums)
	// key on their own subject ids and survive. channel_deliveries cascade.
	if _, err := tx.Exec(ctx, `
		DELETE FROM notifications
		WHERE collective_id = $1 AND subject_id IN (
			SELECT outbox_id FROM interactions
			WHERE collective_id = $1 AND caller_partner = $2
			UNION
			SELECT (response_payload->>'question_id')::uuid FROM interactions
			WHERE collective_id = $1 AND caller_partner = $2
			  AND response_payload->>'question_id' ~ '^[0-9a-f-]{36}$'
			UNION
			SELECT (request_payload->>'conversation_id')::uuid FROM interactions
			WHERE collective_id = $1 AND caller_partner = $2
			  AND request_payload->>'conversation_id' ~ '^[0-9a-f-]{36}$'
			UNION
			SELECT id FROM pending_interactions
			WHERE collective_id = $1 AND caller_partner = $2
		)
	`, cid, partnerID); err != nil {
		return 0, fmt.Errorf("delete notifications: %w", err)
	}

	// Delete the caller's approval-gate holding-pen rows — they carry the
	// request payload verbatim (ADR-0054) and are interaction history in flight.
	if _, err := tx.Exec(ctx, `
		DELETE FROM pending_interactions WHERE collective_id = $1 AND caller_partner = $2
	`, cid, partnerID); err != nil {
		return 0, fmt.Errorf("delete pending_interactions: %w", err)
	}

	// Delete outbox_events that back those interactions.
	if _, err := tx.Exec(ctx, `
		DELETE FROM outbox_events
		WHERE id IN (
			SELECT outbox_id FROM interactions
			WHERE collective_id = $1 AND caller_partner = $2
		)
	`, cid, partnerID); err != nil {
		return 0, fmt.Errorf("delete outbox_events: %w", err)
	}

	// Delete interactions.
	if _, err := tx.Exec(ctx, `
		DELETE FROM interactions WHERE collective_id = $1 AND caller_partner = $2
	`, cid, partnerID); err != nil {
		return 0, fmt.Errorf("delete interactions: %w", err)
	}

	// Delete usage_aggregates.
	if _, err := tx.Exec(ctx, `
		DELETE FROM usage_aggregates WHERE collective_id = $1 AND caller_partner = $2
	`, cid, partnerID); err != nil {
		return 0, fmt.Errorf("delete usage_aggregates: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit: %w", err)
	}
	return interactionCount, nil
}

func (s pgxDeletionStore) ClaimPending(ctx context.Context) (string, string, string, error) {
	var id, cid, partnerID string
	err := s.pool.QueryRow(ctx, `
		UPDATE deletion_requests
		SET status = 'processing'
		WHERE id = (
			SELECT id FROM deletion_requests
			WHERE status = 'pending'
			ORDER BY requested_at
			FOR UPDATE SKIP LOCKED
			LIMIT 1
		)
		RETURNING id::text, collective_id::text, partner_id::text
	`).Scan(&id, &cid, &partnerID)
	return id, cid, partnerID, err
}

func (s pgxDeletionStore) MarkCompleted(ctx context.Context, id string, deletedCount int) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE deletion_requests
		SET status = 'completed', deleted_count = $2, processed_at = now()
		WHERE id = $1
	`, id, deletedCount)
	return err
}

func (s pgxDeletionStore) MarkFailed(ctx context.Context, id, errMsg string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE deletion_requests
		SET status = 'failed', error_msg = $2, processed_at = now()
		WHERE id = $1
	`, id, errMsg)
	return err
}
