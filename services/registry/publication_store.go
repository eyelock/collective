package main

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// bundleRow is the agent + publication metadata behind a YNH plugin bundle.
type bundleRow struct {
	Name           string
	Description    string
	Classification string
	SystemPrompt   string
	ResponseField  string
	OwnerUsername  string
	CollectiveSlug string
	PublishedAt    time.Time
}

// marketplaceRow is one published-agent entry, pre-projection.
type marketplaceRow struct {
	AgentID       string
	Name          string
	Description   string
	OwnerUsername string
	PublishedAt   time.Time
}

// publicationStore is the data-access seam for the marketplace/export surface
// (ADR-0030, Wave 2 C5). The agent owner/workspace lookup and the bundle ACL
// snapshot are intentionally NOT here — they reuse aclStore.AgentMeta and
// aclStore.ListACLs. pgxPublicationStore is the production implementation; SQL
// is moved verbatim, so behaviour is unchanged and the C5 E2E remains the
// safety net.
type publicationStore interface {
	// Publish upserts a publication row; re-publishing refreshes published_at.
	Publish(ctx context.Context, collectiveID, agentID, ownerPartner string) error
	// Unpublish removes the publication; returns rows affected.
	Unpublish(ctx context.Context, collectiveID, agentID string) (int64, error)
	// LoadBundle loads the agent+publication metadata for a published agent.
	// pgx.ErrNoRows if the agent isn't published.
	LoadBundle(ctx context.Context, collectiveID, agentID string) (bundleRow, error)
	// LoadCollectiveSlug resolves a collective id to its slug.
	LoadCollectiveSlug(ctx context.Context, collectiveID string) (string, error)
	// MarketplaceRows lists published agents in a collective, optionally
	// filtered to one owner username.
	MarketplaceRows(ctx context.Context, collectiveID, username string) ([]marketplaceRow, error)
}

// pgxPublicationStore is the Postgres-backed publicationStore.
type pgxPublicationStore struct {
	pool *pgxpool.Pool
}

func (s pgxPublicationStore) Publish(ctx context.Context, collectiveID, agentID, ownerPartner string) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO agent_publications (collective_id, agent_id, owner_partner)
		VALUES ($1, $2, $3)
		ON CONFLICT (collective_id, agent_id)
		DO UPDATE SET published_at = now()
	`, collectiveID, agentID, ownerPartner)
	return err
}

func (s pgxPublicationStore) Unpublish(ctx context.Context, collectiveID, agentID string) (int64, error) {
	ct, err := s.pool.Exec(ctx, `
		DELETE FROM agent_publications
		WHERE agent_id = $1 AND collective_id = $2
	`, agentID, collectiveID)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

func (s pgxPublicationStore) LoadBundle(ctx context.Context, collectiveID, agentID string) (bundleRow, error) {
	var b bundleRow
	err := s.pool.QueryRow(ctx, `
		SELECT a.name, COALESCE(a.description,''), a.classification,
		       COALESCE(a.system_prompt,''), COALESCE(a.response_field,'answer'),
		       p.username, c.slug, ap.published_at
		FROM agent_publications ap
		JOIN agents a      ON a.id = ap.agent_id
		JOIN partners p    ON p.id = ap.owner_partner
		JOIN collectives c ON c.id = ap.collective_id
		WHERE ap.agent_id = $1 AND ap.collective_id = $2
	`, agentID, collectiveID).Scan(&b.Name, &b.Description, &b.Classification, &b.SystemPrompt, &b.ResponseField, &b.OwnerUsername, &b.CollectiveSlug, &b.PublishedAt)
	return b, err
}

func (s pgxPublicationStore) LoadCollectiveSlug(ctx context.Context, collectiveID string) (string, error) {
	var slug string
	err := s.pool.QueryRow(ctx, `SELECT slug FROM collectives WHERE id = $1`, collectiveID).Scan(&slug)
	return slug, err
}

func (s pgxPublicationStore) MarketplaceRows(ctx context.Context, collectiveID, username string) ([]marketplaceRow, error) {
	// hidden_at (ADR-0095): a hidden copy drops from the marketplace listing —
	// a discovery surface — without touching its publication row (reversible).
	query := `
		SELECT a.id::text, a.name, COALESCE(a.description,''), p.username, ap.published_at
		FROM agent_publications ap
		JOIN agents a   ON a.id = ap.agent_id
		JOIN partners p ON p.id = ap.owner_partner
		WHERE ap.collective_id = $1 AND a.hidden_at IS NULL
	`
	args := []any{collectiveID}
	if username != "" {
		query += ` AND p.username = $2`
		args = append(args, username)
	}
	query += ` ORDER BY ap.published_at DESC`

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []marketplaceRow{}
	for rows.Next() {
		var m marketplaceRow
		if err := rows.Scan(&m.AgentID, &m.Name, &m.Description, &m.OwnerUsername, &m.PublishedAt); err != nil {
			continue
		}
		out = append(out, m)
	}
	return out, nil
}
