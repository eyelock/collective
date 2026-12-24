package main

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// stoppedApproval is one approval closed because its decider was deactivated.
// The JSON names match the interaction.executed event the gateway writes when
// an owner stops an interaction, which the logger and notifier project.
type stoppedApproval struct {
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
}

// stopWaitingApprovals stops every interaction waiting on ownerPartnerID's
// approval, records actorPartnerID as the decider, and writes one
// interaction.executed event per interaction in the caller's transaction.
func stopWaitingApprovals(ctx context.Context, tx pgx.Tx, collectiveID, ownerPartnerID, actorPartnerID string) error {
	rows, err := tx.Query(ctx, `
		UPDATE pending_interactions
		SET status = 'stopped', decided_at = now(), decided_by = $3::uuid, result_outbox_id = gen_random_uuid()
		WHERE collective_id = $1 AND owner_partner = $2::uuid AND status = 'pending_approval'
		RETURNING id::text, result_outbox_id::text, collective_id::text, caller_partner::text,
		          agent_id::text, agent_name, owner_partner::text, engagement_level, request_payload
	`, collectiveID, ownerPartnerID, actorPartnerID)
	if err != nil {
		return fmt.Errorf("stop waiting approvals: %w", err)
	}
	defer rows.Close()

	occurredAt := time.Now().UTC().Format(time.RFC3339Nano)
	var stopped []stoppedApproval
	for rows.Next() {
		var pendingID string
		var request []byte
		ev := stoppedApproval{Status: "stopped", OccurredAt: occurredAt}
		if err := rows.Scan(&pendingID, &ev.OutboxID, &ev.CollectiveID, &ev.CallerPartner,
			&ev.AgentID, &ev.AgentName, &ev.OwnerPartner, &ev.EngagementLevel, &request); err != nil {
			return fmt.Errorf("stop waiting approvals: %w", err)
		}
		ev.RequestPayload = request
		ev.ResponsePayload, err = json.Marshal(map[string]string{
			"pending_id": pendingID,
			"message":    "interaction stopped because the agent owner was deactivated",
			"reason":     "owner_deactivated",
		})
		if err != nil {
			return err
		}
		stopped = append(stopped, ev)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("stop waiting approvals: %w", err)
	}

	// The rows are read in full first: the transaction's one connection is busy
	// until then.
	for _, ev := range stopped {
		payload, err := json.Marshal(ev)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, 'interaction.executed', $3)`,
			ev.OutboxID, ev.CollectiveID, payload); err != nil {
			return fmt.Errorf("record stopped interaction: %w", err)
		}
	}
	return nil
}
