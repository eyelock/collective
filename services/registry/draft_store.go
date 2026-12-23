package main

import (
	"context"
	"encoding/json"

	"github.com/jackc/pgx/v5/pgxpool"
)

// draftACL is one ACL row parsed out of a draft's JSONB on save. The json tags
// are load-bearing: this shape is what gets written to acl_changes.after_snapshot.
type draftACL struct {
	Subject string `json:"subject"`
	Level   string `json:"level"`
}

// draftStore is the data-access seam for the agent-builder draft lifecycle
// (ADR-0030, Wave 2 C4). Handlers depend on this interface, not on
// *pgxpool.Pool, so their ownership/validation branches can be unit-tested
// with a fake. pgxDraftStore is the production implementation; SQL — including
// the ADR-0019 save transaction (agent insert + acl rows + acl_changes audit +
// draft delete) — is moved verbatim, so behaviour is unchanged and the C4 E2E
// remains the safety net.
type draftStore interface {
	CreateDraft(ctx context.Context, collectiveID, workspaceID, partnerID string) (string, error)
	// ListDrafts returns the caller's drafts, most recently updated first,
	// bounded by limit/offset (ADR-0139).
	ListDrafts(ctx context.Context, collectiveID, workspaceID, partnerID string, limit, offset int) ([]Draft, error)
	// LoadDraftForOwner returns the draft iff it exists and belongs to the
	// caller; pgx.ErrNoRows (or another error) otherwise — caller responds 404
	// (no existence leak).
	LoadDraftForOwner(ctx context.Context, collectiveID, draftID, partnerID string) (*Draft, error)
	PatchDraft(ctx context.Context, draftJSON string, step int, draftID, collectiveID, partnerID string) error
	DeleteDraft(ctx context.Context, draftID, collectiveID, partnerID string) (int64, error)
	// SaveDraft atomically materialises the draft into an agent + ACL rows +
	// an acl_changes audit row, then deletes the draft. Returns the new agent
	// id; the raw error is returned so the handler can map a unique-violation
	// to 409.
	SaveDraft(ctx context.Context, collectiveID, workspaceID, caller, draftID, name, description, systemPrompt, responseField, riskLevel, preferredModel, preferredVendor string, acls []draftACL) (string, error)
}

// pgxDraftStore is the Postgres-backed draftStore.
type pgxDraftStore struct {
	pool *pgxpool.Pool
}

func (s pgxDraftStore) CreateDraft(ctx context.Context, collectiveID, workspaceID, partnerID string) (string, error) {
	var draftID string
	err := s.pool.QueryRow(ctx, `
		INSERT INTO agent_drafts (collective_id, workspace_id, partner_id)
		VALUES ($1, $2, $3)
		RETURNING id::text
	`, collectiveID, workspaceID, partnerID).Scan(&draftID)
	return draftID, err
}

func (s pgxDraftStore) ListDrafts(ctx context.Context, collectiveID, workspaceID, partnerID string, limit, offset int) ([]Draft, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id::text, collective_id::text, workspace_id::text, partner_id::text,
		       draft, current_step, created_at, updated_at
		FROM agent_drafts
		WHERE collective_id = $1 AND workspace_id = $2 AND partner_id = $3
		ORDER BY updated_at DESC
		LIMIT $4 OFFSET $5
	`, collectiveID, workspaceID, partnerID, limit, offset)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Draft{}
	for rows.Next() {
		var d Draft
		if err := rows.Scan(&d.ID, &d.CollectiveID, &d.WorkspaceID, &d.PartnerID, &d.Draft, &d.CurrentStep, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

func (s pgxDraftStore) LoadDraftForOwner(ctx context.Context, collectiveID, draftID, partnerID string) (*Draft, error) {
	var d Draft
	err := s.pool.QueryRow(ctx, `
		SELECT id::text, collective_id::text, workspace_id::text, partner_id::text,
		       draft, current_step, created_at, updated_at
		FROM agent_drafts
		WHERE id = $1 AND collective_id = $2 AND partner_id = $3
	`, draftID, collectiveID, partnerID).Scan(&d.ID, &d.CollectiveID, &d.WorkspaceID, &d.PartnerID, &d.Draft, &d.CurrentStep, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s pgxDraftStore) PatchDraft(ctx context.Context, draftJSON string, step int, draftID, collectiveID, partnerID string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE agent_drafts
		SET draft = draft || $1::jsonb,
		    current_step = CASE WHEN $2 > 0 THEN $2 ELSE current_step END,
		    updated_at = now()
		WHERE id = $3 AND collective_id = $4 AND partner_id = $5
	`, draftJSON, step, draftID, collectiveID, partnerID)
	return err
}

func (s pgxDraftStore) DeleteDraft(ctx context.Context, draftID, collectiveID, partnerID string) (int64, error) {
	ct, err := s.pool.Exec(ctx, `
		DELETE FROM agent_drafts
		WHERE id = $1 AND collective_id = $2 AND partner_id = $3
	`, draftID, collectiveID, partnerID)
	if err != nil {
		return 0, err
	}
	return ct.RowsAffected(), nil
}

func (s pgxDraftStore) SaveDraft(ctx context.Context, collectiveID, workspaceID, caller, draftID, name, description, systemPrompt, responseField, riskLevel, preferredModel, preferredVendor string, acls []draftACL) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var agentID string
	err = tx.QueryRow(ctx, `
		INSERT INTO agents (collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field, risk_level, preferred_model, preferred_vendor)
		VALUES ($1, $2, $3, $4, NULLIF($5, ''), 'assistant', $6, $7, NULLIF($8, ''), NULLIF($9, ''), $10)
		RETURNING id::text
	`, collectiveID, workspaceID, caller, name, description, systemPrompt, responseField, riskLevel, preferredModel, preferredVendor).Scan(&agentID)
	if err != nil {
		return "", err
	}

	for _, a := range acls {
		if a.Subject == "" || a.Level == "" {
			continue
		}
		if _, err = tx.Exec(ctx, `
			INSERT INTO agent_acls (agent_id, collective_id, subject, level)
			VALUES ($1, $2, $3, $4)
		`, agentID, collectiveID, a.Subject, a.Level); err != nil {
			return "", err
		}
	}

	// Audit snapshot per ADR-0019. before_snapshot=[] (agent didn't exist),
	// after_snapshot = the ACL set we just wrote.
	aclsJSON, _ := json.Marshal(acls)
	if _, err = tx.Exec(ctx, `
		INSERT INTO acl_changes (collective_id, agent_id, changed_by, before_snapshot, after_snapshot, reason)
		VALUES ($1, $2, $3, '[]'::jsonb, $4::jsonb, $5)
	`, collectiveID, agentID, caller, string(aclsJSON), "created via agent builder"); err != nil {
		return "", err
	}

	if _, err = tx.Exec(ctx, `DELETE FROM agent_drafts WHERE id = $1`, draftID); err != nil {
		return "", err
	}

	if err := tx.Commit(ctx); err != nil {
		return "", err
	}
	return agentID, nil
}
