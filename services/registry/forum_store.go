package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// forumAdminStore is the data-access seam for RBAC-gated forum administration
// (Phase 3 #4 / ADR-0050 §2). The registry owns forum *writes* because it is
// the RBAC authority (ADR-0037); the gateway owns forum reads + discussion
// engagement. SQL here is E2E-owned per ADR-0030/0036.
type forumAdminStore interface {
	// CreateForum inserts a forum (channel:create).
	CreateForum(ctx context.Context, f forumInsert) error
	// BindForumSlack sets/clears slack_channel_id (channel:manage). Returns
	// rows affected (0 = no such forum in the collective).
	BindForumSlack(ctx context.Context, collectiveID, forumID, slackChannelID string) (int64, error)
	// ForumOwnership returns who created a forum and whether it is archived.
	// found=false when no such forum exists in the collective.
	ForumOwnership(ctx context.Context, collectiveID, forumID string) (createdBy string, archived bool, found bool, err error)
	// ArchiveForum soft-deletes: stamps archived_at/archived_by. The row stays
	// for audit + the future retention sweep (GDPR posture) — never a hard
	// DELETE here. Idempotent on an already-archived forum.
	ArchiveForum(ctx context.Context, collectiveID, forumID, archivedBy string) error
}

type forumInsert struct {
	ID                    string
	CollectiveID          string
	ScopeType             string
	ScopeID               string
	Slug                  string
	Name                  string
	Description           string
	DiscussionsRestricted bool
	IsAnnouncement        bool
	CreatedBy             string
}

type pgxForumAdminStore struct{ pool *pgxpool.Pool }

func (s pgxForumAdminStore) CreateForum(ctx context.Context, f forumInsert) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO forums (id, collective_id, scope_type, scope_id, slug, name, description, discussions_restricted, is_announcement, created_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
	`, f.ID, f.CollectiveID, f.ScopeType, f.ScopeID, f.Slug, f.Name, f.Description, f.DiscussionsRestricted, f.IsAnnouncement, f.CreatedBy); err != nil {
		return err
	}
	// The creator holds channel.owner AT THIS FORUM's scope (the project.owner
	// pattern): channel:manage flows through RBAC, never created_by predicates.
	if _, err := tx.Exec(ctx, `
		INSERT INTO role_assignments (partner_id, role_id, scope_type, scope_id, collective_id)
		SELECT $1, r.id, 'channel', $2, $3
		FROM roles r WHERE r.slug = 'channel.owner' AND r.collective_id IS NULL
		ON CONFLICT DO NOTHING
	`, f.CreatedBy, f.ID, f.CollectiveID); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

func (s pgxForumAdminStore) BindForumSlack(ctx context.Context, collectiveID, forumID, slackChannelID string) (int64, error) {
	tag, err := s.pool.Exec(ctx,
		`UPDATE forums SET slack_channel_id = $1 WHERE collective_id = $2 AND id = $3`,
		slackChannelID, collectiveID, forumID)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

func (s pgxForumAdminStore) ForumOwnership(ctx context.Context, collectiveID, forumID string) (string, bool, bool, error) {
	var createdBy string
	var archived bool
	err := s.pool.QueryRow(ctx,
		`SELECT created_by::text, archived_at IS NOT NULL FROM forums WHERE collective_id = $1 AND id = $2`,
		collectiveID, forumID).Scan(&createdBy, &archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, false, nil
	}
	if err != nil {
		return "", false, false, err
	}
	return createdBy, archived, true, nil
}

func (s pgxForumAdminStore) ArchiveForum(ctx context.Context, collectiveID, forumID, archivedBy string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE forums SET archived_at = now(), archived_by = $3
		WHERE collective_id = $1 AND id = $2 AND archived_at IS NULL
	`, collectiveID, forumID, archivedBy)
	return err
}
