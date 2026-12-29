package identityproof

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// EndForIntegration ends every proof made through an integration, because it now
// points at another system. Each member keeps the link, not yet proven, and each
// active member is told. Codes and lines still waiting are cancelled. Email
// proofs do not depend on an integration and are left alone. It also records
// when the integration moved, with or without a proof to end: a proof made later
// does not count for what was stored before.
//
// It runs in the transaction that changes the integration.
func EndForIntegration(ctx context.Context, tx pgx.Tx, collectiveID, integrationID, integrationName string) error {
	// Codes and lines first: a proof being made with one finishes before the
	// proofs are read.
	if _, err := tx.Exec(ctx, `
		UPDATE external_identity_challenges c SET expires_at = c.created_at
		FROM external_identities e
		WHERE e.id = c.identity_id AND e.collective_id = c.collective_id
		  AND c.collective_id = $1 AND e.integration_id = $2::uuid AND e.adapter <> 'email'
		  AND c.outcome IS NULL
	`, collectiveID, integrationID); err != nil {
		return fmt.Errorf("cancel codes: %w", err)
	}
	rows, err := tx.Query(ctx, `
		UPDATE external_identities SET ended_at = clock_timestamp(), end_reason = 'integration_changed'
		WHERE collective_id = $1 AND integration_id = $2::uuid AND adapter <> 'email'
		  AND proven_at IS NOT NULL AND ended_at IS NULL
		RETURNING partner_id::text, adapter, address
	`, collectiveID, integrationID)
	if err != nil {
		return fmt.Errorf("end proofs: %w", err)
	}
	type handle struct{ partnerID, adapter, address string }
	ended, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (handle, error) {
		var h handle
		var partner *string
		err := row.Scan(&partner, &h.adapter, &h.address)
		if partner != nil {
			h.partnerID = *partner
		}
		return h, err
	})
	if err != nil {
		return fmt.Errorf("end proofs: %w", err)
	}
	// After the proofs have ended, so each of them ended before the move.
	if _, err := tx.Exec(ctx, `
		INSERT INTO integration_moves (collective_id, integration_id, moved_at)
		VALUES ($1, $2::uuid, clock_timestamp())
	`, collectiveID, integrationID); err != nil {
		return fmt.Errorf("record the move: %w", err)
	}
	told := map[string]bool{}
	for _, h := range ended {
		if h.partnerID == "" {
			continue
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO external_identities (collective_id, partner_id, adapter, address, integration_id)
			VALUES ($1, $2::uuid, $3, $4, $5::uuid)
			ON CONFLICT (collective_id, partner_id, adapter, lower(address), integration_id) WHERE ended_at IS NULL
			DO NOTHING
		`, collectiveID, h.partnerID, h.adapter, h.address, integrationID); err != nil {
			return fmt.Errorf("keep the link: %w", err)
		}
		if told[h.partnerID] {
			continue
		}
		told[h.partnerID] = true
		preview := fmt.Sprintf("The %s integration changed, so handles you proved through it must be proven again under Profile, Integration identities.", integrationName)
		if err := notify(ctx, tx, collectiveID, h.partnerID, preview); err != nil {
			return fmt.Errorf("notify: %w", err)
		}
	}
	return nil
}

// notify puts the notice in an active member's app and on their delivery routes.
func notify(ctx context.Context, tx pgx.Tx, collectiveID, partnerID, preview string) error {
	_, err := tx.Exec(ctx, `
		WITH made AS (
			INSERT INTO notifications (collective_id, recipient_kind, recipient_id, notification_type, subject_id, preview)
			SELECT $1::uuid, 'partner', id, 'external_identity_ended', gen_random_uuid(), $3
			FROM partners WHERE id = $2::uuid AND collective_id = $1::uuid AND deactivated_at IS NULL
			RETURNING id
		)
		INSERT INTO channel_deliveries (notification_id, route_id, status)
		SELECT made.id, dr.id, 'pending'
		FROM made, delivery_routes dr
		WHERE dr.collective_id = $1::uuid AND dr.recipient_kind = 'partner' AND dr.recipient_id = $2::uuid
		  AND dr.enabled = true AND dr.integration_id IS NOT NULL
		ON CONFLICT (notification_id, route_id) DO NOTHING
	`, collectiveID, partnerID, preview)
	return err
}
