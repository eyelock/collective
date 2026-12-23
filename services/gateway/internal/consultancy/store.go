package consultancy

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is the data-access seam for the consultancy engagement level (FR26
// 4th level + FR28, ADR-0044). It mirrors reviewStore (package main): handlers
// depend on this interface, not on *pgxpool.Pool, so the propose-ownership,
// accept/decline state-guard, and turn participant/status branches are
// unit-testable with a fake. PgxStore is the production impl; per ADR-0036
// the SQL seam is E2E-covered, the decision logic in consultancy.go is
// unit-covered.
type Store interface {
	// ProposeEngagement inserts a new engagement (status='proposed') + the
	// propose outbox event, atomically. payloadJSON is the pre-built event.
	ProposeEngagement(ctx context.Context, e EngagementInsert, payloadJSON []byte) error
	// LoadEngagementForTurn returns the participant + status fields a turn-post
	// authz check needs. pgx.ErrNoRows when the engagement is absent.
	LoadEngagementForTurn(ctx context.Context, collectiveID, engagementID string) (provider, client, agentID, status string, err error)
	// PostTurn appends a turn, bumps last_activity_at, and emits the outbox
	// event, atomically.
	PostTurn(ctx context.Context, collectiveID, engagementID, turnID, authorPartner, body, outboxID string, payloadJSON []byte) error
	// LoadEngagementForAction returns the fields the accept/decline/resolve
	// handlers need (joins agents.name). pgx.ErrNoRows when absent.
	LoadEngagementForAction(ctx context.Context, collectiveID, engagementID string) (provider, client, agentID, agentName, status string, err error)
	// LoadEngagementSource returns the engagement's optional source linkage
	// (ADR-0074 slice 3: the review it graduated from). Empty strings when the
	// engagement is standalone. pgx.ErrNoRows when the engagement is absent.
	LoadEngagementSource(ctx context.Context, collectiveID, engagementID string) (sourceKind, sourceID string, err error)
	// SetStatus transitions an engagement guarded on a required current status
	// (proposed→accepted|declined, accepted→resolved) and emits the outbox
	// event, atomically. resolvedBy is written only for the resolve transition
	// (empty otherwise). Returns rows affected (0 = lost the race) without
	// writing the event in that case.
	SetStatus(ctx context.Context, collectiveID, engagementID, fromStatus, toStatus, resolvedBy, outboxID string, payloadJSON []byte) (int64, error)
	// ListEngagements lists engagements the caller participates in (provider or
	// client), optionally filtered by status ("" = all), newest-activity first,
	// bounded by limit/offset (ADR-0139).
	ListEngagements(ctx context.Context, collectiveID, partnerID, statusFilter string, limit, offset int) ([]ConsultancySummary, error)
	// GetEngagement loads one engagement summary. pgx.ErrNoRows when absent.
	GetEngagement(ctx context.Context, collectiveID, engagementID string) (ConsultancySummary, error)
	// ListTurns returns an engagement's turns in posted order.
	ListTurns(ctx context.Context, engagementID string) ([]TurnView, error)
	// ListInboxConsultancy lists engagements needing the caller's attention:
	// proposed engagements where the caller is the client, plus accepted
	// engagements where the caller is a participant. includeAll also returns
	// proposed engagements the caller (as provider) is awaiting a response on.
	ListInboxConsultancy(ctx context.Context, collectiveID, partnerID string, includeAll bool) ([]ConsultancySummary, error)
	// ListBreaches returns an engagement's recorded SLA breaches, newest first
	// (ADR-0052). Empty for engagements with no enforced window or no breaches.
	ListBreaches(ctx context.Context, engagementID string) ([]SLABreach, error)
}

// EngagementInsert carries the columns for proposing a new engagement.
type EngagementInsert struct {
	EngagementID         string
	CollectiveID         string
	ProviderPartner      string
	ClientPartner        string
	AgentID              string
	IntentID             *string // nullable: originating consultancy_intent
	Topic                string
	Scope                string
	CompensationAmount   string // decimal as string; pgx casts to NUMERIC
	CompensationCurrency string
	CompensationNote     *string
	SLANote              *string
	SLAResponseWindow    *string // seconds-as-text for INTERVAL cast; nil = no SLA (ADR-0052)
	OutboxID             string
	SourceKind           string // ADR-0074 slice 3: linkage back to the review it graduated from ("" = standalone)
	SourceID             string
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

// rowScanner is satisfied by both pgx.Row and pgx.Rows. Deliberately
// duplicated from review_store.go (package main) — trivial, avoids an import
// across an unrelated domain boundary.
type rowScanner interface {
	Scan(dest ...any) error
}

// nullIfEmpty maps "" → nil so the optional to_* columns store SQL NULL.
// Deliberately duplicated from transitions_store.go (package main).
func nullIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// consultancySummarySelect is the shared SELECT + joins for engagement
// summaries. Callers append their own WHERE / ORDER clauses. Identical
// projection across inbox, list, and get.
const consultancySummarySelect = `
	SELECT e.id::text, e.provider_partner::text, pp.username,
	       e.client_partner::text, pc.username,
	       e.agent_id::text, a.name,
	       e.topic, e.scope,
	       e.compensation_amount::text, e.compensation_currency,
	       COALESCE(e.compensation_note, ''), COALESCE(e.sla_note, ''),
	       COALESCE(e.sla_response_window::text, ''),
	       e.status, e.proposed_at, e.last_activity_at, e.responded_at, e.resolved_at,
	       (SELECT COUNT(*) FROM consultancy_turns WHERE engagement_id = e.id),
	       COALESCE(e.source_kind, ''), COALESCE(e.source_id, '')
	FROM consultancy_engagements e
	JOIN partners pp ON pp.id = e.provider_partner
	JOIN partners pc ON pc.id = e.client_partner
	JOIN agents   a  ON a.id  = e.agent_id`

// scanConsultancySummary scans one summary row and formats its timestamps.
func scanConsultancySummary(sc rowScanner) (ConsultancySummary, error) {
	var v ConsultancySummary
	var proposedAt, lastActivity time.Time
	var respondedAt, resolvedAt *time.Time
	if err := sc.Scan(&v.ID, &v.ProviderPartner, &v.ProviderUsername, &v.ClientPartner, &v.ClientUsername,
		&v.AgentID, &v.AgentName, &v.Topic, &v.Scope,
		&v.CompensationAmount, &v.CompensationCurrency, &v.CompensationNote, &v.SLANote,
		&v.SLAResponseWindow,
		&v.Status, &proposedAt, &lastActivity, &respondedAt, &resolvedAt, &v.TurnCount,
		&v.SourceKind, &v.SourceID); err != nil {
		return ConsultancySummary{}, err
	}
	v.ProposedAt = proposedAt.UTC().Format(time.RFC3339)
	v.LastActivityAt = lastActivity.UTC().Format(time.RFC3339)
	if respondedAt != nil {
		v.RespondedAt = respondedAt.UTC().Format(time.RFC3339)
	}
	if resolvedAt != nil {
		v.ResolvedAt = resolvedAt.UTC().Format(time.RFC3339)
	}
	return v, nil
}

func (s PgxStore) ProposeEngagement(ctx context.Context, e EngagementInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO consultancy_engagements
		  (id, collective_id, provider_partner, client_partner, agent_id, intent_id,
		   topic, scope, compensation_amount, compensation_currency, compensation_note,
		   sla_note, sla_response_window, outbox_id, source_kind, source_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9::numeric, $10, $11, $12, $13::interval, $14, $15, $16)
	`, e.EngagementID, e.CollectiveID, e.ProviderPartner, e.ClientPartner, e.AgentID, e.IntentID,
		e.Topic, e.Scope, e.CompensationAmount, e.CompensationCurrency, e.CompensationNote,
		e.SLANote, e.SLAResponseWindow, e.OutboxID,
		nullIfEmpty(e.SourceKind), nullIfEmpty(e.SourceID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, e.OutboxID, e.CollectiveID, "interaction.executed", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) LoadEngagementForTurn(ctx context.Context, collectiveID, engagementID string) (provider, client, agentID, status string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT provider_partner::text, client_partner::text, agent_id::text, status
		FROM consultancy_engagements WHERE collective_id = $1 AND id = $2
	`, collectiveID, engagementID).Scan(&provider, &client, &agentID, &status)
	return
}

func (s PgxStore) PostTurn(ctx context.Context, collectiveID, engagementID, turnID, authorPartner, body, outboxID string, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `
		INSERT INTO consultancy_turns (id, collective_id, engagement_id, author_partner, body, outbox_id)
		VALUES ($1, $2, $3, $4, $5, $6)
	`, turnID, collectiveID, engagementID, authorPartner, body, outboxID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE consultancy_engagements SET last_activity_at = now() WHERE id = $1`, engagementID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "interaction.executed", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) LoadEngagementForAction(ctx context.Context, collectiveID, engagementID string) (provider, client, agentID, agentName, status string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT e.provider_partner::text, e.client_partner::text, e.agent_id::text,
		       a.name, e.status
		FROM consultancy_engagements e
		JOIN agents a ON a.id = e.agent_id
		WHERE e.collective_id = $1 AND e.id = $2
	`, collectiveID, engagementID).Scan(&provider, &client, &agentID, &agentName, &status)
	return
}

func (s PgxStore) LoadEngagementSource(ctx context.Context, collectiveID, engagementID string) (sourceKind, sourceID string, err error) {
	err = s.Pool.QueryRow(ctx, `
		SELECT COALESCE(source_kind, ''), COALESCE(source_id, '')
		FROM consultancy_engagements WHERE collective_id = $1 AND id = $2
	`, collectiveID, engagementID).Scan(&sourceKind, &sourceID)
	return
}

func (s PgxStore) SetStatus(ctx context.Context, collectiveID, engagementID, fromStatus, toStatus, resolvedBy, outboxID string, payloadJSON []byte) (int64, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// resolved sets resolved_at/resolved_by; accept/decline set responded_at.
	// All bump last_activity_at and are guarded on the required current status.
	var tag interface{ RowsAffected() int64 }
	if toStatus == "resolved" {
		t, e := tx.Exec(ctx, `
			UPDATE consultancy_engagements
			SET status=$1, resolved_at=now(), resolved_by=$2, last_activity_at=now()
			WHERE collective_id=$3 AND id=$4 AND status=$5
		`, toStatus, resolvedBy, collectiveID, engagementID, fromStatus)
		if e != nil {
			return 0, e
		}
		tag = t
	} else {
		t, e := tx.Exec(ctx, `
			UPDATE consultancy_engagements
			SET status=$1, responded_at=now(), last_activity_at=now()
			WHERE collective_id=$2 AND id=$3 AND status=$4
		`, toStatus, collectiveID, engagementID, fromStatus)
		if e != nil {
			return 0, e
		}
		tag = t
	}
	if tag.RowsAffected() == 0 {
		// Lost the race — status already moved. Don't emit the outbox event.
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

func (s PgxStore) ListEngagements(ctx context.Context, collectiveID, partnerID, statusFilter string, limit, offset int) ([]ConsultancySummary, error) {
	sql := consultancySummarySelect + `
		WHERE e.collective_id = $1
		  AND (e.provider_partner = $2 OR e.client_partner = $2)`
	args := []any{collectiveID, partnerID}
	if statusFilter != "" {
		sql += fmt.Sprintf(" AND e.status = $%d", len(args)+1)
		args = append(args, statusFilter)
	}
	sql += fmt.Sprintf(" ORDER BY e.last_activity_at DESC LIMIT $%d OFFSET $%d", len(args)+1, len(args)+2)
	args = append(args, limit, offset)
	rows, err := s.Pool.Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConsultancySummary{}
	for rows.Next() {
		v, err := scanConsultancySummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) GetEngagement(ctx context.Context, collectiveID, engagementID string) (ConsultancySummary, error) {
	row := s.Pool.QueryRow(ctx, consultancySummarySelect+` WHERE e.collective_id = $1 AND e.id = $2`, collectiveID, engagementID)
	return scanConsultancySummary(row)
}

func (s PgxStore) ListTurns(ctx context.Context, engagementID string) ([]TurnView, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT t.id::text, t.author_partner::text, p.username, t.body, t.posted_at
		FROM consultancy_turns t
		JOIN partners p ON p.id = t.author_partner
		WHERE t.engagement_id = $1
		ORDER BY t.posted_at
	`, engagementID)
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

func (s PgxStore) ListBreaches(ctx context.Context, engagementID string) ([]SLABreach, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT b.owing_partner::text, po.username, b.waiting_partner::text, pw.username,
		       b.due_at, b.detected_at
		FROM consultancy_sla_breaches b
		JOIN partners po ON po.id = b.owing_partner
		JOIN partners pw ON pw.id = b.waiting_partner
		WHERE b.engagement_id = $1
		ORDER BY b.detected_at DESC
	`, engagementID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SLABreach{}
	for rows.Next() {
		var b SLABreach
		var dueAt, detectedAt time.Time
		if err := rows.Scan(&b.OwingPartner, &b.OwingUsername, &b.WaitingPartner, &b.WaitingUsername, &dueAt, &detectedAt); err != nil {
			return nil, err
		}
		b.DueAt = dueAt.UTC().Format(time.RFC3339)
		b.DetectedAt = detectedAt.UTC().Format(time.RFC3339)
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s PgxStore) ListInboxConsultancy(ctx context.Context, collectiveID, partnerID string, includeAll bool) ([]ConsultancySummary, error) {
	// Client sees proposals awaiting their response + accepted engagements they
	// are in. includeAll also surfaces proposals the provider is awaiting on.
	scopeSQL := `AND ((e.status = 'proposed' AND e.client_partner = $2)
	                  OR (e.status = 'accepted' AND (e.provider_partner = $2 OR e.client_partner = $2)))`
	if includeAll {
		scopeSQL = `AND ((e.status IN ('proposed','accepted'))
		                 AND (e.provider_partner = $2 OR e.client_partner = $2))`
	}
	rows, err := s.Pool.Query(ctx, consultancySummarySelect+`
		WHERE e.collective_id = $1
		  `+scopeSQL+`
		ORDER BY e.last_activity_at DESC LIMIT 200`, collectiveID, partnerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ConsultancySummary{}
	for rows.Next() {
		v, err := scanConsultancySummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}
