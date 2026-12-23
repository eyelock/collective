package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// messageView is one FR78 message in an edge thread.
type messageView struct {
	ID              string `json:"message_id"`
	AuthorPartnerID string `json:"author_partner_id"`
	AuthorUsername  string `json:"author_username"`
	Body            string `json:"body"`
	PostedAt        string `json:"posted_at"`
}

type messageStore interface {
	// PostMessage writes the message + emits message.posted (so notifier
	// delivers it to the recipient and logger records the interaction) in one
	// transaction. Returns the message id.
	PostMessage(ctx context.Context, collectiveID, edgeID, authorID, recipientID, body string) (string, error)
	// ListMessages returns the edge's thread, oldest first, bounded by
	// limit/offset (ADR-0139).
	ListMessages(ctx context.Context, edgeID string, limit, offset int) ([]messageView, error)
}

type pgxMessageStore struct {
	pool *pgxpool.Pool
}

func (s pgxMessageStore) PostMessage(ctx context.Context, collectiveID, edgeID, authorID, recipientID, body string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The outbox event is the source of the notification + the logged
	// interaction; we reference its id from the message row so the two are
	// linked (and written together — they can never disagree).
	var outboxID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO outbox_events (collective_id, event_type, payload)
		VALUES ($1, 'message.posted', $2) RETURNING id::text
	`, collectiveID, messagePayload(edgeID, authorID, recipientID)).Scan(&outboxID); err != nil {
		return "", err
	}
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO messages (collective_id, edge_id, author_partner_id, body, outbox_id)
		VALUES ($1, $2, $3, $4, $5) RETURNING id::text
	`, collectiveID, edgeID, authorID, body, outboxID).Scan(&id); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

func (s pgxMessageStore) ListMessages(ctx context.Context, edgeID string, limit, offset int) ([]messageView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id::text, m.author_partner_id::text, p.username, m.body, m.posted_at
		FROM messages m
		JOIN partners p ON p.id = m.author_partner_id
		WHERE m.edge_id = $1
		ORDER BY m.posted_at
		LIMIT $2 OFFSET $3
	`, edgeID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []messageView{}
	for rows.Next() {
		var m messageView
		var posted time.Time
		if err := rows.Scan(&m.ID, &m.AuthorPartnerID, &m.AuthorUsername, &m.Body, &posted); err != nil {
			return nil, err
		}
		m.PostedAt = posted.UTC().Format(time.RFC3339)
		out = append(out, m)
	}
	return out, rows.Err()
}

func messagePayload(edgeID, authorID, recipientID string) []byte {
	body, _ := json.Marshal(map[string]any{
		"edge_id": edgeID, "author_partner_id": authorID, "recipient_partner_id": recipientID,
	})
	return body
}
