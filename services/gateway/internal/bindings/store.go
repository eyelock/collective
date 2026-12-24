// store.go — data-access seam for discussion_bindings and task_bindings
// (Slice B of the binding management plan). Bindings connect a spine record
// (forum/discussion or ticket) to an external adapter channel or issue.
package bindings

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/eyelock/collective/services/gateway/internal/integrations"
)

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

// pausedColumn selects DiscussionBinding.Paused / TaskBinding.Paused: the
// binding's integration is one whose credentials may not be used. It is the
// same condition the credential reads apply.
func pausedColumn(table string) string {
	return `EXISTS (SELECT 1 FROM integrations
		WHERE integrations.id = ` + table + `.partner_integration_id AND NOT ` + integrations.UsableOwner + `)`
}

func (s PgxStore) ListDiscussionBindings(ctx context.Context, collectiveID, scopeType, scopeID string) ([]DiscussionBinding, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, scope_type, scope_id::text, adapter_type, external_ref, is_primary, created_at,
		       partner_integration_id::text, container_id, container_provisioned,
		       `+pausedColumn("discussion_bindings")+`
		FROM discussion_bindings
		WHERE collective_id = $1 AND scope_type = $2 AND scope_id = $3::uuid
		ORDER BY is_primary DESC, created_at
		LIMIT 500
	`, collectiveID, scopeType, scopeID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscussionBinding{}
	for rows.Next() {
		var b DiscussionBinding
		var createdAt time.Time
		if err := rows.Scan(&b.ID, &b.ScopeType, &b.ScopeID, &b.AdapterType, &b.ExternalRef, &b.IsPrimary, &createdAt,
			&b.PartnerIntegrationID, &b.ContainerID, &b.ContainerProvisioned, &b.Paused); err != nil {
			return nil, err
		}
		b.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, b)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("discussion binding list truncated at LIMIT cap",
			"collective_id", collectiveID, "scope_type", scopeType, "scope_id", scopeID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s PgxStore) ListBindingsForDiscussion(ctx context.Context, collectiveID, discussionID string) ([]DiscussionBinding, error) {
	// Discussion-level rows beat forum-level rows for the same adapter_type
	// (specific overrides general — the discussion picked its own destination
	// and shouldn't ALSO fan out to the forum's default channel). The CASE
	// expression sorts 'discussion' before 'forum'; DISTINCT ON keeps only
	// the first row per adapter_type.
	rows, err := s.Pool.Query(ctx, `
		SELECT DISTINCT ON (adapter_type)
		       id::text, scope_type, scope_id::text, adapter_type, external_ref, is_primary, created_at,
		       partner_integration_id::text, container_id, container_provisioned
		FROM discussion_bindings
		WHERE collective_id = $1
		  AND (
		    (scope_type = 'discussion' AND scope_id = $2::uuid)
		    OR (scope_type = 'forum'
		        AND scope_id = (SELECT forum_id FROM discussions WHERE id = $2::uuid))
		  )
		ORDER BY adapter_type,
		         CASE scope_type WHEN 'discussion' THEN 0 ELSE 1 END,
		         is_primary DESC, created_at
		LIMIT 500
	`, collectiveID, discussionID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []DiscussionBinding{}
	for rows.Next() {
		var b DiscussionBinding
		var createdAt time.Time
		if err := rows.Scan(&b.ID, &b.ScopeType, &b.ScopeID, &b.AdapterType, &b.ExternalRef, &b.IsPrimary, &createdAt,
			&b.PartnerIntegrationID, &b.ContainerID, &b.ContainerProvisioned); err != nil {
			return nil, err
		}
		b.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, b)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("discussion binding list truncated at LIMIT cap",
			"collective_id", collectiveID, "discussion_id", discussionID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s PgxStore) CreateDiscussionBinding(ctx context.Context, collectiveID, scopeType, scopeID, adapterType, externalRef string, isPrimary bool, partnerIntegrationID, containerID *string, containerProvisioned bool) (string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if isPrimary {
		if _, err := tx.Exec(ctx, `
			UPDATE discussion_bindings SET is_primary = false
			WHERE collective_id = $1 AND scope_type = $2 AND scope_id = $3::uuid
		`, collectiveID, scopeType, scopeID); err != nil {
			return "", err
		}
	}

	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO discussion_bindings
		  (collective_id, scope_type, scope_id, adapter_type, external_ref, is_primary,
		   partner_integration_id, container_id, container_provisioned)
		VALUES ($1, $2, $3::uuid, $4, $5, $6, $7, $8, $9)
		ON CONFLICT (scope_type, scope_id, adapter_type) DO UPDATE
		  SET external_ref          = EXCLUDED.external_ref,
		      is_primary            = EXCLUDED.is_primary,
		      partner_integration_id = EXCLUDED.partner_integration_id,
		      container_id          = EXCLUDED.container_id,
		      container_provisioned = EXCLUDED.container_provisioned
		RETURNING id::text
	`, collectiveID, scopeType, scopeID, adapterType, externalRef, isPrimary,
		partnerIntegrationID, containerID, containerProvisioned).Scan(&id); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (s PgxStore) DiscussionBindingScope(ctx context.Context, collectiveID, bindingID string) (string, string, bool, error) {
	var scopeType, scopeID string
	err := s.Pool.QueryRow(ctx,
		`SELECT scope_type, scope_id::text FROM discussion_bindings WHERE collective_id = $1 AND id = $2`,
		collectiveID, bindingID).Scan(&scopeType, &scopeID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", false, nil
	}
	if err != nil {
		return "", "", false, err
	}
	return scopeType, scopeID, true, nil
}

func (s PgxStore) DeleteDiscussionBinding(ctx context.Context, collectiveID, bindingID string) error {
	_, err := s.Pool.Exec(ctx,
		`DELETE FROM discussion_bindings WHERE collective_id = $1 AND id = $2::uuid`,
		collectiveID, bindingID)
	return err
}

func (s PgxStore) ListTaskBindings(ctx context.Context, collectiveID, ticketID string) ([]TaskBinding, error) {
	rows, err := s.Pool.Query(ctx, `
		SELECT id::text, ticket_id::text, adapter_type, external_ref, is_primary, created_at,
		       partner_integration_id::text, container_id, container_provisioned,
		       `+pausedColumn("task_bindings")+`
		FROM task_bindings
		WHERE collective_id = $1 AND ticket_id = $2::uuid
		ORDER BY is_primary DESC, created_at
		LIMIT 500
	`, collectiveID, ticketID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TaskBinding{}
	for rows.Next() {
		var b TaskBinding
		var createdAt time.Time
		if err := rows.Scan(&b.ID, &b.TicketID, &b.AdapterType, &b.ExternalRef, &b.IsPrimary, &createdAt,
			&b.PartnerIntegrationID, &b.ContainerID, &b.ContainerProvisioned, &b.Paused); err != nil {
			return nil, err
		}
		b.CreatedAt = createdAt.UTC().Format(time.RFC3339)
		out = append(out, b)
	}
	if len(out) == listTruncationLimit {
		slog.Default().Warn("task binding list truncated at LIMIT cap",
			"collective_id", collectiveID, "ticket_id", ticketID, "limit", listTruncationLimit)
	}
	return out, rows.Err()
}

func (s PgxStore) CreateTaskBinding(ctx context.Context, collectiveID, ticketID, adapterType, externalRef string, isPrimary bool, partnerIntegrationID, containerID *string, containerProvisioned bool) (string, error) {
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if isPrimary {
		if _, err := tx.Exec(ctx, `
			UPDATE task_bindings SET is_primary = false
			WHERE collective_id = $1 AND ticket_id = $2::uuid
		`, collectiveID, ticketID); err != nil {
			return "", err
		}
	}

	var id string
	if err := tx.QueryRow(ctx, `
		INSERT INTO task_bindings
		  (collective_id, ticket_id, adapter_type, external_ref, is_primary,
		   partner_integration_id, container_id, container_provisioned)
		VALUES ($1, $2::uuid, $3, $4, $5, $6, $7, $8)
		ON CONFLICT (ticket_id, adapter_type) DO UPDATE
		  SET external_ref          = EXCLUDED.external_ref,
		      is_primary            = EXCLUDED.is_primary,
		      partner_integration_id = EXCLUDED.partner_integration_id,
		      container_id          = EXCLUDED.container_id,
		      container_provisioned = EXCLUDED.container_provisioned
		RETURNING id::text
	`, collectiveID, ticketID, adapterType, externalRef, isPrimary,
		partnerIntegrationID, containerID, containerProvisioned).Scan(&id); err != nil {
		return "", err
	}
	return id, tx.Commit(ctx)
}

func (s PgxStore) DeleteTaskBinding(ctx context.Context, collectiveID, bindingID string) error {
	_, err := s.Pool.Exec(ctx,
		`DELETE FROM task_bindings WHERE collective_id = $1 AND id = $2::uuid`,
		collectiveID, bindingID)
	return err
}

func (s PgxStore) UpdateTaskBindingExternalRef(ctx context.Context, collectiveID, bindingID, externalRef string) error {
	_, err := s.Pool.Exec(ctx,
		`UPDATE task_bindings SET external_ref = $3 WHERE collective_id = $1 AND id = $2::uuid`,
		collectiveID, bindingID, externalRef)
	return err
}

func (s PgxStore) TaskBindingTicket(ctx context.Context, collectiveID, bindingID string) (string, bool, error) {
	var ticketID string
	err := s.Pool.QueryRow(ctx,
		`SELECT ticket_id::text FROM task_bindings WHERE collective_id = $1 AND id = $2::uuid`,
		collectiveID, bindingID).Scan(&ticketID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", false, nil
	}
	if err != nil {
		return "", false, err
	}
	return ticketID, true, nil
}
