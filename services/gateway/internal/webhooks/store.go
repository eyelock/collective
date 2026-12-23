// store.go — replay protection for inbound webhooks.
//
// Records the unique delivery ID of each inbound webhook. Repeat attempts
// (e.g. a captured GitHub payload re-sent) hit the UNIQUE constraint and
// are claimed=false, so the handler returns 200 without re-processing.
package webhooks

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store is webhooks' own dedup seam.
type Store interface {
	// ClaimDelivery returns true when this delivery_id is fresh (just inserted),
	// false when it was already seen (handler should silently 200, since the
	// external sender will retry until 2xx). An error means the DB is unhappy
	// — the handler can decide to fail open or closed.
	ClaimDelivery(ctx context.Context, adapterType, deliveryID string) (claimed bool, err error)
}

// PgxStore is the Postgres-backed Store.
type PgxStore struct {
	Pool *pgxpool.Pool
}

func (s PgxStore) ClaimDelivery(ctx context.Context, adapterType, deliveryID string) (bool, error) {
	// RETURNING-on-conflict gives us a single row per fresh insert and zero
	// rows on conflict. pgx.ErrNoRows == "this delivery was already seen".
	var id string
	err := s.Pool.QueryRow(ctx, `
		INSERT INTO webhook_deliveries (adapter_type, delivery_id)
		VALUES ($1, $2)
		ON CONFLICT (adapter_type, delivery_id) DO NOTHING
		RETURNING id::text
	`, adapterType, deliveryID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}
