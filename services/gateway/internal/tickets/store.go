// store.go — data-access seam for the Tickets domain (ADR-0066 slice 4).
// PgxStore is the Postgres-backed implementation; its SQL is E2E-owned.
// Handlers depend on the Store interface so they are unit-testable with a fake.
package tickets

import (
	"context"
	"database/sql"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) ListProjects(ctx context.Context, collectiveID string) ([]TicketProjectSummary, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, slug, display_name, COALESCE(description, ''), status
		FROM projects
		WHERE collective_id = $1 AND status = 'active'
		ORDER BY display_name
	`, collectiveID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TicketProjectSummary{}
	for rows.Next() {
		var v TicketProjectSummary
		if err := rows.Scan(&v.ID, &v.Slug, &v.DisplayName, &v.Description, &v.Status); err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s PgxStore) CreateTicket(ctx context.Context, t TicketInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	lifecycle := t.Lifecycle
	if lifecycle == "" {
		lifecycle = "draft"
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO tickets (id, collective_id, project_id, title, body, created_by,
		                     assignee_partner, assignee_agent, lifecycle,
		                     source_kind, source_id, outbox_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
	`, t.TicketID, t.CollectiveID, nullableUUID(t.ProjectID), t.Title, t.Body, t.CreatedBy,
		nullableUUID(t.AssigneePartner), nullableUUID(t.AssigneeAgent), lifecycle,
		nullableStr(t.SourceKind), nullableUUID(t.SourceID), t.OutboxID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, t.OutboxID, t.CollectiveID, "ticket.created", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// LEFT JOIN on projects: project_id is nullable now (ADR-0072 §2), so a
// standalone task has no project row — slug/name come back NULL.
const ticketSummarySelect = `
	SELECT t.id::text, t.project_id::text, p.slug, p.display_name,
	       t.title, t.body, t.status, COALESCE(t.external_status, ''), t.lifecycle,
	       t.assignee_partner::text, t.assignee_agent::text,
	       t.source_kind, t.source_id::text,
	       t.created_by::text, ps.username,
	       t.created_at, t.updated_at,
	       (SELECT COUNT(*) FROM ticket_comments c WHERE c.ticket_id = t.id AND c.deleted_at IS NULL)
	FROM tickets t
	LEFT JOIN projects p  ON p.id  = t.project_id
	JOIN      partners ps ON ps.id = t.created_by`

func scanTicketSummary(sc rowScanner) (TicketSummary, error) {
	var v TicketSummary
	var createdAt, updatedAt time.Time
	var projectID, projectSlug, projectName, assigneePartner, assigneeAgent sql.NullString
	var sourceKind, sourceID sql.NullString
	if err := sc.Scan(
		&v.ID, &projectID, &projectSlug, &projectName,
		&v.Title, &v.Body, &v.Status, &v.ExternalStatus, &v.Lifecycle,
		&assigneePartner, &assigneeAgent,
		&sourceKind, &sourceID,
		&v.CreatedBy, &v.CreatedByUsername,
		&createdAt, &updatedAt, &v.CommentCount,
	); err != nil {
		return TicketSummary{}, err
	}
	v.ProjectID = projectID.String
	v.ProjectSlug = projectSlug.String
	v.ProjectName = projectName.String
	v.AssigneePartner = assigneePartner.String
	v.AssigneeAgent = assigneeAgent.String
	v.SourceKind = sourceKind.String
	v.SourceID = sourceID.String
	v.CreatedAt = createdAt.UTC().Format(time.RFC3339)
	v.UpdatedAt = updatedAt.UTC().Format(time.RFC3339)
	return v, nil
}

// nullableUUID returns nil for "" (→ SQL NULL) and the string otherwise. pgx
// casts the string to uuid via the column type.
func nullableUUID(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// nullableStr returns nil for "" (→ SQL NULL) and the string otherwise. Same as
// nullableUUID but named for plain TEXT columns (e.g. source_kind).
func nullableStr(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func (s PgxStore) GetTicket(ctx context.Context, collectiveID, ticketID string) (TicketSummary, error) {
	row := s.Pool.QueryRow(ctx, ticketSummarySelect+`
		WHERE t.collective_id = $1 AND t.id = $2`, collectiveID, ticketID)
	return scanTicketSummary(row)
}

func (s PgxStore) ListTickets(ctx context.Context, collectiveID string, f TicketFilter, limit, offset int) ([]TicketSummary, error) {
	q := ticketSummarySelect + ` WHERE t.collective_id = $1`
	args := []any{collectiveID}
	switch {
	case f.ProjectID == ProjectNone:
		q += ` AND t.project_id IS NULL`
	case f.ProjectID != "":
		args = append(args, f.ProjectID)
		q += ` AND t.project_id = $` + itoa(len(args))
	}
	if f.Status != "" {
		args = append(args, f.Status)
		q += ` AND t.status = $` + itoa(len(args))
	}
	if f.Lifecycle != "" {
		args = append(args, f.Lifecycle)
		q += ` AND t.lifecycle = $` + itoa(len(args))
	}
	if f.AssigneePartner != "" {
		args = append(args, f.AssigneePartner)
		q += ` AND t.assignee_partner = $` + itoa(len(args))
	}
	if len(f.AssigneeAgents) > 0 {
		args = append(args, f.AssigneeAgents)
		q += ` AND t.assignee_agent = ANY($` + itoa(len(args)) + `::uuid[])`
	}
	// Source collaboration (ADR-0073): both kind + id required together.
	if f.SourceKind != "" && f.SourceID != "" {
		args = append(args, f.SourceKind)
		q += ` AND t.source_kind = $` + itoa(len(args))
		args = append(args, f.SourceID)
		q += ` AND t.source_id = $` + itoa(len(args))
	}
	args = append(args, limit)
	q += ` ORDER BY t.updated_at DESC LIMIT $` + itoa(len(args))
	args = append(args, offset)
	q += ` OFFSET $` + itoa(len(args))

	rows, err := s.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TicketSummary{}
	for rows.Next() {
		v, err := scanTicketSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
	return out, rows.Err()
}

// itoa converts a small int to its decimal string for SQL placeholder building.
func itoa(n int) string {
	const digits = "0123456789"
	if n < 10 {
		return string(digits[n])
	}
	return string(digits[n/10]) + string(digits[n%10])
}

func (s PgxStore) UpdateTicket(ctx context.Context, collectiveID, ticketID string, fields TicketUpdate, outboxID string, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// COALESCE keeps title/body/status/lifecycle unchanged on nil. For the
	// nullable, clearable columns (project_id, assignee_*) a non-nil pointer to
	// "" must write NULL, so we pass them through nullableEmptyToNull and gate the
	// column update on "was a value supplied at all?" using the *Set flags.
	if _, err := tx.Exec(ctx, `
		UPDATE tickets
		SET title            = COALESCE($3, title),
		    body             = COALESCE($4, body),
		    status           = COALESCE($5, status),
		    lifecycle        = COALESCE($6, lifecycle),
		    project_id       = CASE WHEN $7  THEN $8::uuid  ELSE project_id       END,
		    assignee_partner = CASE WHEN $9  THEN $10::uuid ELSE assignee_partner END,
		    assignee_agent   = CASE WHEN $11 THEN $12::uuid ELSE assignee_agent   END,
		    updated_at       = now()
		WHERE id = $1 AND collective_id = $2
	`, ticketID, collectiveID,
		fields.Title, fields.Body, fields.Status, fields.Lifecycle,
		fields.ProjectID != nil, ptrEmptyToNull(fields.ProjectID),
		fields.AssigneePartner != nil, ptrEmptyToNull(fields.AssigneePartner),
		fields.AssigneeAgent != nil, ptrEmptyToNull(fields.AssigneeAgent),
	); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "ticket.updated", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// ptrEmptyToNull maps a *string to a SQL value: nil OR pointer-to-"" → SQL NULL,
// otherwise the string. Pairs with a "field != nil" gate so a nil pointer is a
// no-op (the CASE branch is skipped) while a pointer-to-"" actively clears.
func ptrEmptyToNull(p *string) any {
	if p == nil || *p == "" {
		return nil
	}
	return *p
}

func (s PgxStore) GetTicketLifecycle(ctx context.Context, collectiveID, ticketID string) (string, error) {
	var lifecycle string
	err := s.Pool.QueryRow(ctx, `
		SELECT lifecycle FROM tickets WHERE id = $1 AND collective_id = $2
	`, ticketID, collectiveID).Scan(&lifecycle)
	return lifecycle, err
}

func (s PgxStore) PromoteTicket(ctx context.Context, collectiveID, ticketID, outboxID string, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Idempotent: re-promoting an already-'ticket' row is a no-op on the column.
	if _, err := tx.Exec(ctx, `
		UPDATE tickets
		SET lifecycle = 'ticket', updated_at = now()
		WHERE id = $1 AND collective_id = $2 AND lifecycle <> 'ticket'
	`, ticketID, collectiveID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "ticket.promoted", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) AddComment(ctx context.Context, c CommentInsert, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var authorPartner, authorAgent, authorExternal *string
	if c.AuthorPartner != "" {
		authorPartner = &c.AuthorPartner
	}
	if c.AuthorAgent != "" {
		authorAgent = &c.AuthorAgent
	}
	if c.AuthorExternal != "" {
		authorExternal = &c.AuthorExternal
	}
	authorStatus := "mapped"
	if authorPartner == nil && authorAgent == nil {
		authorStatus = "unmapped"
	}
	var externalRef *string
	if c.ExternalRef != "" {
		externalRef = &c.ExternalRef
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO ticket_comments (id, ticket_id, collective_id, author_partner, author_agent, author_external, author_status, body, outbox_id, external_ref,
		   inbound_adapter, inbound_integration_id, inbound_personal, inbound_owner_id)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
	`, c.CommentID, c.TicketID, c.CollectiveID, authorPartner, authorAgent, authorExternal, authorStatus, c.Body, c.OutboxID, externalRef,
		nullableStr(c.InboundAdapter), nullableUUID(c.Origin.IntegrationID), c.Origin.Personal, nullableUUID(c.Origin.OwnerPartnerID)); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		UPDATE tickets SET updated_at = now() WHERE id = $1
	`, c.TicketID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, c.OutboxID, c.CollectiveID, "ticket.comment.added", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) ListComments(ctx context.Context, ticketID string) ([]TicketCommentView, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT c.id::text,
		       COALESCE(c.author_partner::text, ''), COALESCE(pp.username, ''),
		       COALESCE(c.author_agent::text, ''),  COALESCE(a.name, ''),
		       COALESCE(c.author_external, ''),
		       c.body, c.created_at,
		       c.inbound_personal, COALESCE(c.inbound_owner_id::text, ''),
		       COALESCE(c.inbound_integration_id::text, '')
		FROM ticket_comments c
		LEFT JOIN partners pp ON pp.id = c.author_partner
		LEFT JOIN agents   a  ON a.id  = c.author_agent
		WHERE c.ticket_id = $1 AND c.deleted_at IS NULL
		ORDER BY c.created_at
	`, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TicketCommentView{}
	for rows.Next() {
		var v TicketCommentView
		var createdAt time.Time
		if err := rows.Scan(&v.ID, &v.AuthorPartner, &v.AuthorUsername,
			&v.AuthorAgent, &v.AuthorAgentName, &v.AuthorExternal, &v.Body, &createdAt,
			&v.ExternalOrigin.Personal, &v.ExternalOrigin.OwnerPartnerID, &v.ExternalOrigin.IntegrationID); err != nil {
			return nil, err
		}
		v.ExternalOrigin.At = createdAt
		v.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

// inboundCommentMatch is the WHERE clause for a CommentSelector ($1-$6). Rows
// stored before inbound_adapter existed all came from GitHub issues.
const inboundCommentMatch = `
		WHERE collective_id = $1 AND ticket_id = $2 AND external_ref = $3 AND deleted_at IS NULL
		  AND COALESCE(inbound_adapter, 'github-issues') = $4
		  AND (NOT $5::boolean OR inbound_integration_id = $6::uuid)`

func (sel CommentSelector) args() []any {
	return []any{sel.CollectiveID, sel.TicketID, sel.ExternalRef, sel.Adapter, sel.Personal, nullableUUID(sel.IntegrationID)}
}

func (s PgxStore) UpdateCommentByExternalRef(ctx context.Context, sel CommentSelector, newBody string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE ticket_comments SET body = $7`+inboundCommentMatch,
		append(sel.args(), newBody)...)
	return err
}

func (s PgxStore) TombstoneCommentByExternalRef(ctx context.Context, sel CommentSelector) error {
	_, err := s.Pool.Exec(ctx, `UPDATE ticket_comments SET deleted_at = now()`+inboundCommentMatch, sel.args()...)
	return err
}

func (s PgxStore) CloseTicket(ctx context.Context, collectiveID, ticketID, resolution, outboxID string, payloadJSON []byte) error {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// "close" maps to the new spine vocab status 'done' (ADR-0072 §3, was
	// 'closed'). external_status still carries the adapter-raw resolution text.
	if _, err := tx.Exec(ctx, `
		UPDATE tickets
		SET status          = 'done',
		    external_status = $3,
		    updated_at      = now()
		WHERE id = $1 AND collective_id = $2
	`, ticketID, collectiveID, resolution); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload) VALUES ($1, $2, $3, $4)
	`, outboxID, collectiveID, "ticket.closed", payloadJSON); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s PgxStore) AgentOwner(ctx context.Context, collectiveID, agentID string) (string, bool, error) {
	var owner string
	// COALESCE: a collective-owned agent (ADR-0094) has NULL owner_partner;
	// '' means "no partner owner" and never matches a caller in the authz.
	err := s.Pool.QueryRow(ctx, `
		SELECT COALESCE(owner_partner::text, '') FROM agents
		WHERE collective_id = $1 AND id = $2
	`, collectiveID, agentID).Scan(&owner)
	if err == pgx.ErrNoRows {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return owner, true, nil
}
