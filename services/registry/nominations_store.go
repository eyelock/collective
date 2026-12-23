package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// nomination is the internal shape of a nominations row.
type nomination struct {
	ID                 string
	CollectiveID       string
	AssociatePartnerID string
	WorkspaceID        string
	Status             string
}

// nominationView is the collective.admin's review shape.
type nominationView struct {
	ID                   string `json:"nomination_id"`
	AssociateUsername    string `json:"associate_username"`
	AssociateDisplayName string `json:"associate_display_name"`
	NominatedByUsername  string `json:"nominated_by_username"`
	Rationale            string `json:"rationale"`
	Status               string `json:"status"`
	CreatedAt            string `json:"created_at"`
}

type nominationStore interface {
	CreateNomination(ctx context.Context, collectiveID, associateID, nominatedBy, workspaceID, rationale string) (string, error)
	// ListNominations returns the collective.admin review queue, newest first,
	// bounded by limit/offset (ADR-0139).
	ListNominations(ctx context.Context, collectiveID, status string, limit, offset int) ([]nominationView, error)
	NominationByID(ctx context.Context, collectiveID, id string) (nomination, error)

	// Approve promotes the Associate to full Partner (FR63): provision their
	// workspace + workspace.owner, dissolve their introducing edges, and mark the
	// nomination approved — all in one transaction. Returns the new workspace id.
	Approve(ctx context.Context, collectiveID, nominationID, resolvedBy string) (string, error)
	Decline(ctx context.Context, collectiveID, nominationID, resolvedBy string) error
}

type pgxNominationStore struct {
	pool *pgxpool.Pool
}

func (s pgxNominationStore) CreateNomination(ctx context.Context, collectiveID, associateID, nominatedBy, workspaceID, rationale string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO nominations (collective_id, associate_partner_id, nominated_by, workspace_id, rationale)
		VALUES ($1, $2, $3, $4, NULLIF($5,'')) RETURNING id::text
	`, collectiveID, associateID, nominatedBy, workspaceID, rationale).Scan(&id); err != nil {
		return "", err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "membership.nominated", map[string]any{
		"nomination_id": id, "associate_partner_id": associateID, "nominated_by": nominatedBy,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return id, nil
}

func (s pgxNominationStore) ListNominations(ctx context.Context, collectiveID, status string, limit, offset int) ([]nominationView, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT n.id::text, a.username, a.display_name, nb.username,
		       COALESCE(n.rationale,''), n.status, n.created_at
		FROM nominations n
		JOIN partners a  ON a.id  = n.associate_partner_id
		JOIN partners nb ON nb.id = n.nominated_by
		WHERE n.collective_id = $1 AND ($2 = '' OR n.status = $2)
		ORDER BY n.created_at DESC
		LIMIT $3 OFFSET $4
	`, collectiveID, status, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []nominationView{}
	for rows.Next() {
		var v nominationView
		var created time.Time
		if err := rows.Scan(&v.ID, &v.AssociateUsername, &v.AssociateDisplayName, &v.NominatedByUsername,
			&v.Rationale, &v.Status, &created); err != nil {
			return nil, err
		}
		v.CreatedAt = created.UTC().Format(time.RFC3339)
		out = append(out, v)
	}
	return out, rows.Err()
}

func (s pgxNominationStore) NominationByID(ctx context.Context, collectiveID, id string) (nomination, error) {
	var n nomination
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, associate_partner_id::text, workspace_id::text, status
		FROM nominations WHERE collective_id = $1 AND id = $2
	`, collectiveID, id).Scan(&n.ID, &n.CollectiveID, &n.AssociatePartnerID, &n.WorkspaceID, &n.Status)
	return n, err
}

func (s pgxNominationStore) Approve(ctx context.Context, collectiveID, nominationID, resolvedBy string) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// Who is being promoted?
	var associateID, username, displayName string
	if err := tx.QueryRow(ctx, `
		SELECT n.associate_partner_id::text, p.username, p.display_name
		FROM nominations n JOIN partners p ON p.id = n.associate_partner_id
		WHERE n.id = $1 AND n.collective_id = $2
	`, nominationID, collectiveID).Scan(&associateID, &username, &displayName); err != nil {
		return "", err
	}

	// Provision their workspace (ADR-0017: one per Partner) + workspace.owner.
	var workspaceID string
	if err := tx.QueryRow(ctx, `
		INSERT INTO workspaces (collective_id, slug, display_name)
		VALUES ($1, $2, $3) RETURNING id::text
	`, collectiveID, username, displayName+"'s workspace").Scan(&workspaceID); err != nil {
		return "", err
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id, granted_by)
		VALUES ($1, (SELECT id FROM roles WHERE slug='workspace.owner' AND collective_id IS NULL),
		        'workspace', $2, $3, $4)
	`, associateID, workspaceID, collectiveID, resolvedBy); err != nil {
		return "", err
	}

	// Copy-on-create (ADR-0095): the promoted Partner's fresh workspace gets
	// the CURRENT template set, same as every other partner-birth path. Same
	// transaction — a copy failure rolls the promotion back whole.
	if _, _, err := copyTemplatesInto(ctx, tx, collectiveID, associateID, workspaceID); err != nil {
		return "", err
	}

	// Dissolve their introducing edges (ADR-0077: promotion ends the durable
	// relationship). Agent ACL grants + project shares are left intact — a
	// promoted Partner keeps the working access, now managed as a peer.
	if _, err := tx.Exec(ctx,
		`UPDATE network_membership SET status='removed', updated_at=now() WHERE member_partner_id=$1`, associateID); err != nil {
		return "", err
	}

	// Mark approved + emit.
	if _, err := tx.Exec(ctx, `
		UPDATE nominations SET status='approved', resolved_by=$2, resolved_at=now()
		WHERE id=$1
	`, nominationID, resolvedBy); err != nil {
		return "", err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "membership.approved", map[string]any{
		"nomination_id": nominationID, "associate_partner_id": associateID, "workspace_id": workspaceID,
	}); err != nil {
		return "", err
	}
	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return workspaceID, nil
}

func (s pgxNominationStore) Decline(ctx context.Context, collectiveID, nominationID, resolvedBy string) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		UPDATE nominations SET status='declined', resolved_by=$2, resolved_at=now()
		WHERE id=$1 AND collective_id=$3
	`, nominationID, resolvedBy, collectiveID); err != nil {
		return err
	}
	if err := emitOutbox(ctx, tx, collectiveID, "membership.declined", map[string]any{
		"nomination_id": nominationID,
	}); err != nil {
		return err
	}
	return tx.Commit(ctx)
}
