package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// confirmationStore is the data-access seam for the ADR-0168 discovery
// consent gate. Mirrors pendingStore's shape (ADR-0054) with the decider
// flipped: the requester confirms/declines a hand-off to an agent they don't
// own, not the agent's owner approving inbound work.
type confirmationStore interface {
	// FindActive returns an existing row for (conversation_id, agent_id,
	// requester) that is still pending or already confirmed and unexpired —
	// so a repeat discovery attempt in the same conversation neither re-asks
	// after a confirm nor duplicates a still-open pending row. No rows found
	// is a nil record, not an error (the caller creates a fresh one).
	FindActive(ctx context.Context, collectiveID, conversationID, agentID, requester string) (*confirmationRecord, error)
	// Create parks a new pending row.
	Create(ctx context.Context, ins confirmationInsert) error
	// LoadForDecision returns the fields the confirm/decline handlers need.
	// Nil record, nil error when absent or expired (treated identically —
	// both mean "nothing to decide", the caller responds 404/409 either way).
	LoadForDecision(ctx context.Context, collectiveID, id string) (*confirmationRecord, error)
	// Confirm transitions pending→confirmed (guarded on status+expiry).
	// Returns rows affected (0 = expired / already decided / lost the race).
	Confirm(ctx context.Context, collectiveID, id, decidedBy string) (int64, error)
	// Decline transitions pending→declined (guarded). Returns rows affected.
	Decline(ctx context.Context, collectiveID, id, decidedBy string) (int64, error)
}

type confirmationInsert struct {
	ID                 string
	CollectiveID       string
	ConversationID     string
	RequesterPartner   string
	AgentID            string
	AgentName          string
	AgentOwnerUsername string
	Teaser             string
	EngagementLevel    string
	RequestPayload     []byte // raw JSON; replayed verbatim on confirm
	AgentSnapshot      []byte // raw JSON registryAgent, pinned at propose time
}

type confirmationRecord struct {
	ID                 string
	CollectiveID       string
	ConversationID     string
	RequesterPartner   string
	AgentID            string
	AgentName          string
	AgentOwnerUsername string
	Teaser             string
	EngagementLevel    string
	RequestPayload     []byte
	AgentSnapshot      []byte
	Status             string
}

type pgxConfirmationStore struct{ pool *pgxpool.Pool }

func (s pgxConfirmationStore) FindActive(ctx context.Context, collectiveID, conversationID, agentID, requester string) (*confirmationRecord, error) {
	var r confirmationRecord
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, conversation_id, requester_partner::text,
		       agent_id::text, agent_name, agent_owner_username, teaser, engagement_level,
		       request_payload, agent_snapshot, status
		FROM pending_agent_confirmations
		WHERE collective_id = $1 AND conversation_id = $2 AND agent_id = $3 AND requester_partner = $4
		  AND status IN ('pending', 'confirmed') AND expires_at > now()
		ORDER BY created_at DESC LIMIT 1
	`, collectiveID, conversationID, agentID, requester).Scan(
		&r.ID, &r.CollectiveID, &r.ConversationID, &r.RequesterPartner,
		&r.AgentID, &r.AgentName, &r.AgentOwnerUsername, &r.Teaser, &r.EngagementLevel,
		&r.RequestPayload, &r.AgentSnapshot, &r.Status)
	if err != nil {
		return nil, ignoreNoRows(err)
	}
	return &r, nil
}

func (s pgxConfirmationStore) Create(ctx context.Context, ins confirmationInsert) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO pending_agent_confirmations
		  (id, collective_id, conversation_id, requester_partner, agent_id, agent_name,
		   agent_owner_username, teaser, engagement_level, request_payload, agent_snapshot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, ins.ID, ins.CollectiveID, ins.ConversationID, ins.RequesterPartner, ins.AgentID, ins.AgentName,
		ins.AgentOwnerUsername, ins.Teaser, ins.EngagementLevel, ins.RequestPayload, ins.AgentSnapshot)
	return err
}

func (s pgxConfirmationStore) LoadForDecision(ctx context.Context, collectiveID, id string) (*confirmationRecord, error) {
	var r confirmationRecord
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, conversation_id, requester_partner::text,
		       agent_id::text, agent_name, agent_owner_username, teaser, engagement_level,
		       request_payload, agent_snapshot, status
		FROM pending_agent_confirmations
		WHERE collective_id = $1 AND id = $2 AND expires_at > now()
	`, collectiveID, id).Scan(
		&r.ID, &r.CollectiveID, &r.ConversationID, &r.RequesterPartner,
		&r.AgentID, &r.AgentName, &r.AgentOwnerUsername, &r.Teaser, &r.EngagementLevel,
		&r.RequestPayload, &r.AgentSnapshot, &r.Status)
	if err != nil {
		return nil, ignoreNoRows(err)
	}
	return &r, nil
}

func (s pgxConfirmationStore) Confirm(ctx context.Context, collectiveID, id, decidedBy string) (int64, error) {
	return s.transition(ctx, collectiveID, id, "confirmed", decidedBy)
}

func (s pgxConfirmationStore) Decline(ctx context.Context, collectiveID, id, decidedBy string) (int64, error) {
	return s.transition(ctx, collectiveID, id, "declined", decidedBy)
}

func (s pgxConfirmationStore) transition(ctx context.Context, collectiveID, id, toStatus, decidedBy string) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE pending_agent_confirmations
		SET status = $1, decided_at = now()
		WHERE collective_id = $2 AND id = $3 AND status = 'pending'
		  AND requester_partner = $4 AND expires_at > now()
	`, toStatus, collectiveID, id, decidedBy)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// ignoreNoRows maps pgx.ErrNoRows to (nil, nil) — absence is not an error for
// this store's read paths, it just means "nothing to decide".
func ignoreNoRows(err error) error {
	if err == nil || errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	return err
}
