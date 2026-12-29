// Package pending is the data-access seam for the FR31 interaction approval
// gate (ADR-0054). Handlers depend on the Store interface, not on
// *pgxpool.Pool, so the ownership + status-guard branches in approval.go are
// unit-testable with a fake. PgxStore is the production impl; per ADR-0036
// the SQL seam is E2E-covered, the decision logic in approval.go is
// unit-covered (ADR-0176 Tier 1).
//
// InteractionInsert/Record/View is the deferred-invocation state (mirrors
// review_threads / consultancy_engagements). A row ends with one
// interaction.executed outbox event so the meter / logger / notifier
// projections work unchanged; this table holds the state the gateway
// approves or stops.
package pending

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// ErrOwnerDeactivated is returned by Park when the owner who would have to
// decide has been deactivated: nothing is queued.
var ErrOwnerDeactivated = errors.New("owner deactivated")

// Store is the data-access seam for the FR31 interaction approval gate.
type Store interface {
	// Park inserts a pending_interactions row (status='pending_approval') and
	// the pending_approval outbox event, atomically. The outbox event's id is
	// the row id (ins.ID), so the caller's interaction_id maps to the projected
	// pending_approval interaction.
	Park(ctx context.Context, ins InteractionInsert, payloadJSON []byte) error
	// LoadForDecision returns the fields the approve/stop handlers need to
	// re-invoke + authorise. pgx.ErrNoRows when the row is absent.
	LoadForDecision(ctx context.Context, collectiveID, id string) (Record, error)
	// Claim transitions pending_approval→approved (guarded) before the agent is
	// run, so that only one request runs it (ADR-0197). result_outbox_id stays
	// NULL until RecordResult. Returns rows affected (0 = not pending).
	Claim(ctx context.Context, collectiveID, id, decidedBy string) (int64, error)
	// RecordResult stores result_outbox_id on a claimed row and emits the real
	// interaction.executed event, atomically. Returns rows affected (0 = the
	// row is gone or its result is already recorded) without emitting then.
	RecordResult(ctx context.Context, collectiveID, id, resultOutboxID string, payloadJSON []byte) (int64, error)
	// ListUnrecorded lists, across collectives, the rows claimed more than
	// olderThan ago that still have no result, oldest first.
	ListUnrecorded(ctx context.Context, olderThan time.Duration, limit int) ([]Record, error)
	// Stop transitions pending_approval→stopped (guarded) and emits the stopped
	// event, atomically. Returns rows affected (0 = lost the race / not pending).
	Stop(ctx context.Context, collectiveID, id, decidedBy, outboxID string, payloadJSON []byte) (int64, error)
	// ListPendingForOwner lists pending_approval interactions awaiting the
	// caller's decision (caller is the agent owner), newest first, bounded by
	// limit/offset (ADR-0139).
	ListPendingForOwner(ctx context.Context, collectiveID, ownerPartner string, limit, offset int) ([]InteractionView, error)
}

// InteractionInsert carries the columns for parking an interaction.
type InteractionInsert struct {
	ID              string
	CollectiveID    string
	AgentID         string
	AgentName       string
	CallerPartner   string
	OwnerPartner    string
	EngagementLevel string
	RequestPayload  []byte // raw JSON; replayed verbatim on approve
	AgentSnapshot   []byte // raw JSON registryAgent; the invoke config as-of-request
}

// Record is what the approve/stop handlers load to re-invoke + authorise.
type Record struct {
	ID              string
	CollectiveID    string
	AgentID         string
	AgentName       string
	CallerPartner   string
	OwnerPartner    string
	EngagementLevel string
	Status          string
	RequestPayload  []byte
	AgentSnapshot   []byte
}

// InteractionView is the read shape for GET /v1/interactions?status=pending_approval.
type InteractionView struct {
	ID              string `json:"interaction_id"`
	AgentID         string `json:"agent_id"`
	AgentName       string `json:"agent_name"`
	CallerPartner   string `json:"caller_partner"`
	CallerUsername  string `json:"caller_username"`
	OwnerPartner    string `json:"owner_partner"`
	EngagementLevel string `json:"engagement_level"`
	Status          string `json:"status"`
	CreatedAt       string `json:"created_at"`
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct{ Pool *pgxpool.Pool }

func (s PgxStore) Park(ctx context.Context, ins InteractionInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The lock orders this against a deactivation: either it stops the row
	// inserted here, or this sees the owner deactivated and inserts nothing.
	var active bool
	if err := tx.QueryRow(ctx, `
		SELECT deactivated_at IS NULL FROM partners
		WHERE collective_id = $1 AND id = $2 FOR SHARE
	`, ins.CollectiveID, ins.OwnerPartner).Scan(&active); err != nil {
		return fmt.Errorf("check owner: %w", err)
	}
	if !active {
		return ErrOwnerDeactivated
	}

	if _, err := tx.Exec(ctx, `
		INSERT INTO pending_interactions
		  (id, collective_id, agent_id, agent_name, caller_partner, owner_partner,
		   engagement_level, request_payload, agent_snapshot)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
	`, ins.ID, ins.CollectiveID, ins.AgentID, ins.AgentName, ins.CallerPartner, ins.OwnerPartner,
		ins.EngagementLevel, ins.RequestPayload, ins.AgentSnapshot); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, ins.ID, ins.CollectiveID, "interaction.executed", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) LoadForDecision(ctx context.Context, collectiveID, id string) (Record, error) {
	var r Record
	err := s.Pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, agent_id::text, agent_name,
		       caller_partner::text, owner_partner::text, engagement_level, status,
		       request_payload, agent_snapshot
		FROM pending_interactions WHERE collective_id = $1 AND id = $2
	`, collectiveID, id).Scan(&r.ID, &r.CollectiveID, &r.AgentID, &r.AgentName,
		&r.CallerPartner, &r.OwnerPartner, &r.EngagementLevel, &r.Status,
		&r.RequestPayload, &r.AgentSnapshot)
	return r, err
}

func (s PgxStore) Claim(ctx context.Context, collectiveID, id, decidedBy string) (int64, error) {
	tag, err := s.Pool.Exec(ctx, `
		UPDATE pending_interactions
		SET status = 'approved', decided_at = now(), decided_by = $1
		WHERE collective_id = $2 AND id = $3 AND status = 'pending_approval'
	`, decidedBy, collectiveID, id)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s PgxStore) RecordResult(ctx context.Context, collectiveID, id, resultOutboxID string, payloadJSON []byte) (int64, error) {
	return s.closeWithEvent(ctx, collectiveID, resultOutboxID, payloadJSON, `
		UPDATE pending_interactions SET result_outbox_id = $1
		WHERE collective_id = $2 AND id = $3 AND status = 'approved' AND result_outbox_id IS NULL
	`, resultOutboxID, collectiveID, id)
}

func (s PgxStore) ListUnrecorded(ctx context.Context, olderThan time.Duration, limit int) ([]Record, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, collective_id::text, agent_id::text, agent_name,
		       caller_partner::text, owner_partner::text, engagement_level, status,
		       request_payload
		FROM pending_interactions
		WHERE status = 'approved' AND result_outbox_id IS NULL
		  AND decided_at < now() - make_interval(secs => $1)
		ORDER BY decided_at
		LIMIT $2
	`, olderThan.Seconds(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Record
	for rows.Next() {
		var r Record
		if err := rows.Scan(&r.ID, &r.CollectiveID, &r.AgentID, &r.AgentName,
			&r.CallerPartner, &r.OwnerPartner, &r.EngagementLevel, &r.Status,
			&r.RequestPayload); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s PgxStore) Stop(ctx context.Context, collectiveID, id, decidedBy, outboxID string, payloadJSON []byte) (int64, error) {
	return s.closeWithEvent(ctx, collectiveID, outboxID, payloadJSON, `
		UPDATE pending_interactions
		SET status = 'stopped', decided_at = now(), decided_by = $1, result_outbox_id = $2
		WHERE collective_id = $3 AND id = $4 AND status = 'pending_approval'
	`, decidedBy, outboxID, collectiveID, id)
}

// closeWithEvent runs a guarded update and emits the interaction.executed event
// under outboxID in one tx. When the update matches no row, nothing is emitted.
func (s PgxStore) closeWithEvent(ctx context.Context, collectiveID, outboxID string, payloadJSON []byte, update string, args ...any) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, update, args...)
	if err != nil {
		return 0, err
	}
	if tag.RowsAffected() == 0 {
		// Lost the race — already decided. Don't emit the event.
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

func (s PgxStore) ListPendingForOwner(ctx context.Context, collectiveID, ownerPartner string, limit, offset int) ([]InteractionView, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT pi.id::text, pi.agent_id::text, pi.agent_name,
		       pi.caller_partner::text, cp.username,
		       pi.owner_partner::text, pi.engagement_level, pi.status, pi.created_at
		FROM pending_interactions pi
		JOIN partners cp ON cp.id = pi.caller_partner
		WHERE pi.collective_id = $1 AND pi.owner_partner = $2 AND pi.status = 'pending_approval'
		ORDER BY pi.created_at DESC
		LIMIT $3 OFFSET $4
	`, collectiveID, ownerPartner, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []InteractionView{}
	for rows.Next() {
		var v InteractionView
		var createdAt time.Time
		if err := rows.Scan(&v.ID, &v.AgentID, &v.AgentName, &v.CallerPartner, &v.CallerUsername,
			&v.OwnerPartner, &v.EngagementLevel, &v.Status, &createdAt); err != nil {
			return nil, err
		}
		v.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}
