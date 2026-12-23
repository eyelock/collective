// template_store.go — the ADR-0095 template-copy seam.
//
// SeedTemplatesToPartner runs the SAME copy partner-creation performs
// (tools/provision-partner copyTemplateAgents): each CURRENT collective
// template (owner_scope='collective', is_template, not withdrawn) is copied
// into the target partner's workspace as a partner-owned agent — fresh UUID,
// the template's name / description / classification / system_prompt /
// response_field as they stand right now, plus the template's ACLs. The
// (collective_id, owner_partner, name) unique key arbitrates idempotency: a
// partner who already has a same-named agent keeps theirs (skipped), so
// re-running seeds nothing twice and never overwrites an edited copy.
package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type templateStore interface {
	// SeedTemplatesToPartner copies every current template the partner lacks
	// into their workspace, in one transaction. Returns the template names
	// copied and the ones skipped (already present by name).
	SeedTemplatesToPartner(ctx context.Context, collectiveID, partnerID, workspaceID string) (seeded, skipped []string, err error)
}

type pgxTemplateStore struct {
	pool *pgxpool.Pool
}

func (s pgxTemplateStore) SeedTemplatesToPartner(ctx context.Context, collectiveID, partnerID, workspaceID string) ([]string, []string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	seeded, skipped, err := copyTemplatesInto(ctx, tx, collectiveID, partnerID, workspaceID)
	if err != nil {
		return nil, nil, err
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, nil, err
	}
	return seeded, skipped, nil
}

// copyTemplatesInto copies every current template the partner lacks into the
// given workspace, inside the caller's transaction — shared by the admin seed
// endpoint and nomination-approve (the path most real partners arrive by);
// tools/provision-partner mirrors the same SQL for direct mode.
func copyTemplatesInto(ctx context.Context, tx pgx.Tx, collectiveID, partnerID, workspaceID string) (seeded, skipped []string, err error) {
	type templateRow struct {
		id, name, description, classification, systemPrompt, responseField string
	}
	rows, err := tx.Query(ctx, `
		SELECT id::text, name, COALESCE(description, ''), classification, system_prompt, response_field
		FROM agents
		WHERE collective_id = $1 AND owner_scope = 'collective' AND is_template AND withdrawn_at IS NULL
		ORDER BY name
	`, collectiveID)
	if err != nil {
		return nil, nil, err
	}
	var templates []templateRow
	for rows.Next() {
		var t templateRow
		if err := rows.Scan(&t.id, &t.name, &t.description, &t.classification, &t.systemPrompt, &t.responseField); err != nil {
			rows.Close()
			return nil, nil, err
		}
		templates = append(templates, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}

	seeded, skipped = []string{}, []string{}
	for _, t := range templates {
		var copyID string
		err := tx.QueryRow(ctx, `
			INSERT INTO agents (collective_id, workspace_id, owner_partner, name, description, classification, system_prompt, response_field)
			VALUES ($1, $2, $3, $4, NULLIF($5, ''), $6, $7, $8)
			ON CONFLICT (collective_id, owner_partner, name) DO NOTHING
			RETURNING id::text
		`, collectiveID, workspaceID, partnerID, t.name, t.description, t.classification, t.systemPrompt, t.responseField).Scan(&copyID)
		if errors.Is(err, pgx.ErrNoRows) {
			skipped = append(skipped, t.name)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO agent_acls (collective_id, agent_id, subject, level)
			SELECT collective_id, $1, subject, level FROM agent_acls WHERE agent_id = $2
		`, copyID, t.id); err != nil {
			return nil, nil, err
		}
		seeded = append(seeded, t.name)
	}
	return seeded, skipped, nil
}
