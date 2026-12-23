// Package echo implements echo-suppression (ADR-0066 §2.8; extracted
// ADR-0176 Tier 1).
//
// When the gateway posts a message outbound via a binding, the external
// system (Slack, GitHub) fires a webhook for that same message back to
// our inbound endpoint. Without this layer the inbound dispatcher would
// write a duplicate spine stub.
//
// At outbound time we record (adapter_type, external_ref, spine_id, ts).
// At inbound time we look up by (adapter_type, external_ref) within a
// 10-minute window; a hit drops the inbound event silently.
package echo

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// DedupWindow is how long an outbound record is treated as a "we just
// posted this" claim. 10 minutes matches ADR-0066 §2.8's stated default.
const DedupWindow = 10 * time.Minute

// Store is the data-access seam for adapter_outbound_log.
type Store interface {
	// RecordOutbound writes the dedup row at the moment of send. spineID is
	// the discussion_messages.id or ticket_comments.id whose content was sent.
	RecordOutbound(ctx context.Context, collectiveID, adapterType, externalRef, spineID string) error
	// IsOutboundEcho returns true when (adapterType, externalRef) was recorded
	// within DedupWindow — i.e. this inbound event is our own echo.
	IsOutboundEcho(ctx context.Context, collectiveID, adapterType, externalRef string) (bool, error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) RecordOutbound(ctx context.Context, collectiveID, adapterType, externalRef, spineID string) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO adapter_outbound_log
		  (collective_id, adapter_type, external_ref, spine_message_id, posted_at)
		VALUES ($1, $2, $3, $4::uuid, now())
	`, collectiveID, adapterType, externalRef, spineID)
	return err
}

func (s PgxStore) IsOutboundEcho(ctx context.Context, collectiveID, adapterType, externalRef string) (bool, error) {
	// Postgres' interval text parser doesn't accept Go's time.Duration.String()
	// format ("10m0s"); pass an integer second count and multiply by `interval '1 second'`.
	windowSeconds := int(DedupWindow.Seconds())
	var exists bool
	err := s.Pool.QueryRow(ctx, fmt.Sprintf(`
		SELECT EXISTS (
		  SELECT 1 FROM adapter_outbound_log
		  WHERE collective_id = $1
		    AND adapter_type  = $2
		    AND external_ref  = $3
		    AND posted_at     > now() - interval '%d seconds'
		)
	`, windowSeconds), collectiveID, adapterType, externalRef).Scan(&exists)
	return exists, err
}
