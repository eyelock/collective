// E2E-owned seam — ADR-0036. pgxWithdrawalStore is the SQL implementation of
// withdrawalStore; unit tests use a fake. All DB paths are exercised by T35.
package main

import (
	"context"
	"encoding/json"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

type withdrawalStore interface {
	// IsAgentActive returns the agent name if the agent is active (withdrawn_at IS NULL).
	// Returns an error (treated as 409 by the handler) if already withdrawn or not found.
	IsAgentActive(ctx context.Context, cid, agentID string) (string, error)
	// Withdraw stamps withdrawn_at, marks interactions historical, deletes the
	// marketplace publication, writes outbox + notifications for affected
	// callers, all in one transaction.
	Withdraw(ctx context.Context, cid, agentID, agentName, ownerPartner string) (time.Time, error)
}

type pgxWithdrawalStore struct{ pool *pgxpool.Pool }

func (s pgxWithdrawalStore) IsAgentActive(ctx context.Context, cid, agentID string) (string, error) {
	var name string
	err := s.pool.QueryRow(ctx,
		`SELECT name FROM agents WHERE collective_id = $1 AND id = $2 AND withdrawn_at IS NULL`,
		cid, agentID,
	).Scan(&name)
	return name, err
}

func (s pgxWithdrawalStore) Withdraw(ctx context.Context, cid, agentID, agentName, ownerPartner string) (time.Time, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return time.Time{}, err
	}
	defer tx.Rollback(ctx) //nolint:errcheck

	// 1. Stamp withdrawn_at.
	var withdrawnAt time.Time
	if err := tx.QueryRow(ctx,
		`UPDATE agents SET withdrawn_at = now()
		 WHERE id = $1 AND collective_id = $2 AND withdrawn_at IS NULL
		 RETURNING withdrawn_at`,
		agentID, cid,
	).Scan(&withdrawnAt); err != nil {
		return time.Time{}, err
	}

	// 2. Mark all prior interactions historical.
	if _, err := tx.Exec(ctx,
		`UPDATE interactions SET is_historical = true WHERE collective_id = $1 AND agent_id = $2`,
		cid, agentID,
	); err != nil {
		return time.Time{}, err
	}

	// 3. Unpublish atomically (ADR-0055) — the marketplace bundle 404s the
	// instant the withdrawal commits, never observably later.
	if _, err := tx.Exec(ctx,
		`DELETE FROM agent_publications WHERE collective_id = $1 AND agent_id = $2`,
		cid, agentID,
	); err != nil {
		return time.Time{}, err
	}

	// 4. Collect distinct callers (not the owner) for notification. A
	// collective-owned agent (ADR-0094) has no owner_partner — pass NULL so the
	// exclusion is a no-op and every caller is notified.
	var ownerArg any
	if ownerPartner != "" {
		ownerArg = ownerPartner
	}
	callerRows, err := tx.Query(ctx,
		`SELECT DISTINCT caller_partner::text FROM interactions
		 WHERE collective_id = $1 AND agent_id = $2 AND NOT is_test
		   AND ($3::uuid IS NULL OR caller_partner != $3::uuid)`,
		cid, agentID, ownerArg,
	)
	if err != nil {
		return time.Time{}, err
	}
	var callers []string
	for callerRows.Next() {
		var pid string
		if scanErr := callerRows.Scan(&pid); scanErr == nil {
			callers = append(callers, pid)
		}
	}
	callerRows.Close()

	// 5. Write outbox audit event.
	payload, _ := json.Marshal(map[string]any{
		"agent_id":      agentID,
		"agent_name":    agentName,
		"owner_partner": ownerPartner,
		"withdrawn_at":  withdrawnAt.UTC().Format(time.RFC3339),
	})
	if _, err := tx.Exec(ctx,
		`INSERT INTO outbox_events (collective_id, event_type, payload)
		 VALUES ($1, 'agent_withdrawn', $2)`,
		cid, payload,
	); err != nil {
		return time.Time{}, err
	}

	// 6. Notify each affected caller. ON CONFLICT DO NOTHING for idempotency.
	// The preview names the owner: template copies (ADR-0095) mean several
	// same-named agents coexist, and "its owner" alone doesn't say whose.
	ownerName := "the collective"
	if ownerPartner != "" {
		_ = tx.QueryRow(ctx,
			`SELECT username FROM partners WHERE collective_id = $1 AND id = $2`,
			cid, ownerPartner,
		).Scan(&ownerName)
	}
	preview := "Agent '" + agentName + "' by " + ownerName + " has been withdrawn"
	for _, callerID := range callers {
		if _, err := tx.Exec(ctx, `
			INSERT INTO notifications
			  (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			VALUES ($1, 'partner', $2::uuid, 'agent_withdrawn', $3::uuid, $4)
			ON CONFLICT (recipient_kind, recipient_id, notification_type, subject_id) DO NOTHING`,
			cid, callerID, agentID, preview,
		); err != nil {
			return time.Time{}, err
		}
	}

	return withdrawnAt, tx.Commit(ctx)
}
