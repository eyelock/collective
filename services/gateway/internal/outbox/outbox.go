// Package outbox is the data-access seam for the transactional outbox (NFR3).
// The gateway emits one tagged event per interaction; handlers depend on the
// Store interface, not on *pgxpool.Pool, so the emit-and-respond branches can
// be unit-tested with a fake. PgxStore moves the INSERT verbatim, so behaviour
// is unchanged and the existing E2E remains the safety net (ADR-0176 Tier 1).
// The multi-row transactions (question submission, review turns) stay in
// their own concern stores; this covers only the single-event emit path.
package outbox

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"
)

// Store writes one outbox_events row. payloadJSON is the pre-built,
// already-marshalled event payload.
type Store interface {
	InsertOutbox(ctx context.Context, id, collectiveID, eventType string, payloadJSON []byte) error
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) InsertOutbox(ctx context.Context, id, collectiveID, eventType string, payloadJSON []byte) error {
	_, err := s.Pool.Exec(ctx, `
		INSERT INTO outbox_events (id, collective_id, event_type, payload)
		VALUES ($1, $2, $3, $4)
	`, id, collectiveID, eventType, payloadJSON)
	return err
}
